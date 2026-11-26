package codexhistory

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	errWriterBusy          = errors.New("Codex 写者正在使用该线程，已中止日志发布")
	errMaintenanceBusy     = errors.New("Codex 正在压缩或迁移，已中止日志发布")
	errCoordinationTimeout = errors.New("等待 Codex 发布协调锁超时")
	errRolloutForm         = errors.New("日志的明文或压缩形态已变化，无法安全发布")
)

const publicationWait = 2 * time.Second

// 文件名中的 rollout UUID 可与 SQLite/首行中的逻辑线程 ID 不同。
// live_writer 按逻辑线程加锁，压缩发布方还会按文件名的 UUID 探测。
func publicationIDs(r Rollout) ([]string, error) {
	id := r.ID
	if !filepath.IsLocal(id+".lock") || len(id) == 0 || len(id) > 100 || strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		return nil, errors.New("无法确定安全的线程锁文件名")
	}
	if parsed, err := uuid.Parse(id); err == nil {
		id = parsed.String()
	}
	ids := []string{id}
	name := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(r.Path), ".zst"), ".jsonl")
	core, ok := strings.CutPrefix(name, "rollout-")
	if !ok || len(core) < 20 || core[19] != '-' {
		return ids, nil
	}
	if _, err := time.Parse("2006-01-02T15-04-05", core[:19]); err != nil {
		return ids, nil
	}
	thread, segment, reverted := strings.Cut(core[20:], "_")
	names := []string{thread}
	if reverted {
		names = append(names, segment)
	}
	for _, raw := range names {
		u, err := uuid.Parse(raw)
		if err != nil {
			return nil, errors.New("规范 rollout 文件名含无法解析的 UUID")
		}
		if key := u.String(); !slices.Contains(ids, key) {
			ids = append(ids, key)
		}
	}
	return ids, nil
}

// 同一目录只允许一种表示。无锁的 lineage 物化也可能发布 .jsonl，
// 因而持锁前后以及最终核验都需检查另一种表示是否出现。
func checkRolloutForm(d *rolloutDisk) error {
	peer, compressed := strings.CutSuffix(d.name, ".zst")
	if !compressed {
		peer = d.name + ".zst"
	}
	_, err := d.root.Lstat(peer)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return errors.Join(errRolloutForm, err)
}

func openLockDirectory(home *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := home.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	info, err := home.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("Codex 锁目录类型异常 %s", name)
	}
	dir, err := home.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		dir.Close()
		return nil, errRolloutChanged
	}
	return dir, nil
}

func openLockFile(dir *os.Root, name string, create bool) (*os.File, error) {
	flags := os.O_RDWR | rolloutOpenFlags
	if create {
		flags |= os.O_CREATE
	}
	before, err := dir.Lstat(name)
	if err != nil && !(create && errors.Is(err, os.ErrNotExist)) {
		return nil, err
	}
	if before != nil && !before.Mode().IsRegular() {
		return nil, errors.New("Codex 锁路径不是普通文件")
	}
	f, err := dir.OpenFile(name, flags, 0600)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err == nil {
		err = checkLockName(dir, name, actual)
	}
	if err != nil || before != nil && !os.SameFile(actual, before) {
		f.Close()
		return nil, errors.Join(errRolloutChanged, err)
	}
	return f, nil
}

func checkLockName(dir *os.Root, name string, opened os.FileInfo) error {
	info, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !os.SameFile(info, opened) {
		return errRolloutChanged
	}
	n, err := fileLinkCount(filepath.Join(dir.Name(), name), info)
	if err != nil || n != 1 {
		return errors.Join(errRolloutChanged, err)
	}
	return nil
}

func lockForPublication(ctx context.Context, f *os.File, wait time.Duration, busy error) error {
	deadline := time.Now().Add(wait)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, err := tryPublicationLock(f, false)
		if err != nil || ok {
			return err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return busy
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(left, 50*time.Millisecond)):
			if !time.Now().Before(deadline) {
				return busy
			}
		}
	}
}

type heldPublicationLock struct {
	dir             *os.Root
	directory, name string
	info            os.FileInfo
}

func (lock heldPublicationLock) check(home *os.Root) error {
	parent, err := home.Lstat(lock.directory)
	if err != nil {
		return err
	}
	pinned, err := lock.dir.Stat(".")
	if err != nil {
		return err
	}
	if !parent.IsDir() || !os.SameFile(parent, pinned) {
		return errRolloutChanged
	}
	return checkLockName(lock.dir, lock.name, lock.info)
}

func probeThreadLocks(dir *os.Root, ids []string) error {
	for _, id := range ids {
		thread, err := openLockFile(dir, id+".lock", false)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		ok, err := tryPublicationLock(thread, false)
		if ok {
			err = errors.Join(err, unlockPublication(thread))
		}
		err = errors.Join(err, thread.Close())
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w：%s", errWriterBusy, id)
		}
	}
	return nil
}

// preview 只打开现有锁且不等待；线程锁在任何模式下都不创建。
// 两把锁均由打开的句柄持有，后取得的协调锁先释放。
func withPublicationLocks(ctx context.Context, r Rollout, preview bool, wait time.Duration, publish func() error) (result error) {
	ids, err := publicationIDs(r)
	if err != nil {
		return err
	}
	home, err := os.OpenRoot(r.Home)
	if err != nil {
		return err
	}
	defer home.Close()
	var held []heldPublicationLock
	for _, spec := range []struct {
		dir, name string
		wait      time.Duration
		busy      error
	}{
		{".tmp", "rollout-maintenance.lock", 0, errMaintenanceBusy},
		{"thread-writer-locks", ".coordination.lock", wait, errCoordinationTimeout},
	} {
		dir, err := openLockDirectory(home, spec.dir, !preview)
		if preview && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		defer dir.Close()
		f, err := openLockFile(dir, spec.name, !preview)
		if preview && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		defer f.Close()
		if err = lockForPublication(ctx, f, spec.wait, spec.busy); err != nil {
			return err
		}
		defer func() { result = errors.Join(result, unlockPublication(f)) }()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		held = append(held, heldPublicationLock{dir, spec.dir, spec.name, info})
		if spec.dir == "thread-writer-locks" {
			if err = probeThreadLocks(dir, ids); err != nil {
				return err
			}
		}
	}
	for _, lock := range held {
		if err := lock.check(home); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publish()
}

// 在一次打开的句柄上计算 SHA-256。锁外流式读取前缀，锁内读取最多
// 4 KiB 的末尾并完成全文件哈希，再以身份、系统变更时间、大小和
// mtime 核对前缀仍属于同一文件版本。回拨 mtime 也会改变系统变更时间。
type publicationDigest struct {
	file       *rolloutFile
	prefix     hash.Hash
	change     int64
	tailOffset int64
}

func hashForPublication(ctx context.Context, f *rolloutFile) (publicationDigest, error) {
	change, err := publicationChangeTime(f.File, f.info)
	if err != nil {
		return publicationDigest{}, err
	}
	offset := max(f.info.Size()-4096, 0)
	h := sha256.New()
	if _, err := io.CopyN(h, rolloutReader{ctx, f}, offset); err != nil {
		return publicationDigest{}, err
	}
	return publicationDigest{f, h, change, offset}, nil
}

func (p publicationDigest) verify(expected string) error {
	tail := make([]byte, p.file.info.Size()-p.tailOffset)
	if _, err := p.file.ReadAt(tail, p.tailOffset); err != nil {
		return err
	}
	p.prefix.Write(tail)
	if rolloutHash(p.prefix) != expected {
		return errRolloutChanged
	}
	if _, err := p.file.check(true); err != nil {
		return err
	}
	info, err := p.file.Stat()
	if err != nil {
		return err
	}
	now, err := publicationChangeTime(p.file.File, info)
	if err != nil || now != p.change {
		return errors.Join(errRolloutChanged, err)
	}
	return nil
}

func publishRollout(ctx context.Context, r Rollout, d *rolloutDisk, publish func() error) error {
	if err := preparePublicationDirectory(d); err != nil {
		return err
	}
	if err := checkWriterBinaries(r.Writers); err != nil {
		return err
	}
	if r.run != nil && r.run.guard != nil {
		if err := r.run.guard(ctx); err != nil {
			return err
		}
	}
	err := withPublicationLocks(ctx, r, false, publicationWait, func() error {
		if err := checkWriterBinaries(r.Writers); err != nil {
			return err
		}
		if err := checkRolloutForm(d); err != nil {
			return err
		}
		if err := publish(); err != nil {
			return err
		}
		return errors.Join(syncPublicationDirectory(d), checkRolloutForm(d))
	})
	if err != nil || r.Format != "jsonl.zst" {
		return err
	}
	// 引用方不取线程锁，可能已打开旧压缩帧、尚未硬链接发布明文。
	// 在协调锁外再次核对客户端；若它已经退出，复核其发布的另一种表示。
	if r.run != nil && r.run.guard != nil {
		if err := r.run.guard(ctx); err != nil {
			return err
		}
	}
	return checkRolloutForm(d)
}
