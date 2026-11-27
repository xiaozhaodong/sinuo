package codexhistory

// 只为重建旧版磁盘批次的兼容性测试服务；新版执行入口使用整批快照。
import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

func interruptedLegacyBatch(t *testing.T, m *Manager, preview Report) Report {
	t.Helper()
	p := m.preview
	p.Version = 0
	p.Blocked = map[string]bool{}
	for i, l := range p.Logs {
		var err error
		p.Logs[i], err = inspectRollout(t.Context(), l.Home, l.ID, l.Path, p.Target, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if p.Logs[i].Action == "block" {
			p.Blocked[l.ID] = true
		}
	}
	unlock, err := m.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	b, err := m.newBatch(p)
	if err != nil {
		t.Fatal(err)
	}
	r := batchReport(b, preview.Discovery, -1)
	err = m.watchClients(t.Context(), p, func(ctx context.Context) error { return m.apply(ctx, b, &r, m.recheckScope) })
	if err == nil {
		err = m.fault("before-complete")
	}
	if err == nil {
		t.Fatal("旧版样本未触发中断")
	}
	b.step.State = "interrupted"
	b.step.Message = err.Error()
	if err := b.save(); err != nil {
		t.Fatal(err)
	}
	r.State = "interrupted"
	r.Message = err.Error()
	return r
}
func inspectRollout(ctx context.Context, home, threadID, indexedPath, target string, now time.Time) (r Rollout, err error) {
	r = Rollout{Path: indexedPath, ID: threadID, Target: target, Action: "skip", run: &rolloutRun{}}
	if err := ctx.Err(); err != nil {
		return r, err
	}
	if target == "" || !utf8.ValidString(target) || len(target) > maxRolloutHead/4 {
		return r, errors.New("无效的目标 provider")
	}
	disk, metadata, err := locateRolloutRef(home, indexedPath)
	if disk != nil {
		r.Home, r.Path = disk.home, disk.path()
		defer disk.root.Close()
	}
	if metadata.info != nil {
		r.Identity, r.Atime = metadata.identity, metadata.atime
		r.Mtime, r.Mode, r.Size = metadata.info.ModTime(), metadata.info.Mode().Perm(), metadata.info.Size()
	}
	if err != nil {
		r.Reason = rolloutOpenReason(err)
		return r, nil
	}
	r.Format = "jsonl"
	if strings.HasSuffix(disk.name, ".zst") {
		r.Format = "jsonl.zst"
	}
	file, err := disk.open(os.O_RDONLY)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, errRolloutChanged) || errors.Is(err, errUnsafeRolloutFile) {
			return r, errors.Join(errRolloutChanged, err)
		}
		r.Reason = rolloutOpenReason(err)
		return r, nil
	}
	if file.identity != metadata.identity || !sameRolloutState(file.info, metadata.info) {
		file.Close()
		return r, errRolloutChanged
	}
	defer func() {
		err = errors.Join(err, file.finishRead())
	}()
	reader := bufio.NewReader(rolloutReader{ctx, file})
	content, err := readRolloutContent(ctx, reader, r)
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	if err != nil {
		switch {
		case errors.Is(err, errRolloutThreadID), errors.Is(err, errRolloutCompression):
			r.Reason = err.Error()
		default:
			r.Reason = errRolloutMetadata.Error()
		}
		return r, nil
	}
	r.OldProvider = content.line.provider
	r.HeadSize = len(content.line.original)
	r.HeadHash = rolloutBytesHash(content.line.original)
	r.Action, r.Reason = rolloutDecision(content.line, now, r.Mtime)
	r.Rewrite = r.Action == "update" && (r.Format == "jsonl.zst" || len(content.line.updated) != r.HeadSize)
	if r.Format == "jsonl.zst" {
		r.BeforeHash = rolloutBytesHash(content.raw)
		if r.Action == "update" {
			replacement, err := encodeRollout(ctx, content.line.updated, content.tail)
			if errors.Is(err, errRolloutCompression) {
				r.Action, r.Reason, r.Rewrite = "skip", errRolloutCompression.Error(), false
				return r, nil
			}
			if err != nil {
				return r, err
			}
			r.AfterHash = rolloutBytesHash(replacement)
			r.AfterSize = int64(len(replacement))
		}
		return r, nil
	}
	err = inspectPlainRollout(reader, &r, content.line)
	return r, err
}

func rolloutDecision(line rolloutLine, now, modified time.Time) (action, reason string) {
	switch {
	case line.updated == nil:
		return "aligned", ""
	case len(line.updated) == len(line.original):
		return "update", ""
	case line.paginated:
		return "block", "分页首行无空间，未迁移"
	case len(line.updated) > maxRolloutHead:
		return "skip", "改写首行超过安全读取上限"
	case gjson.GetBytes(line.original, "payload.history_mode").Exists() && gjson.GetBytes(line.original, "payload.history_mode").Type != gjson.Null:
		return "skip", "无法确认日志是否使用字节偏移，跳过增长改写"
	case modified.IsZero() || now.Sub(modified) < time.Minute:
		return "skip", "文件最近修改或时间不可确认，跳过增长改写"
	default:
		return "update", ""
	}
}

func inspectPlainRollout(reader io.Reader, r *Rollout, line rolloutLine) error {
	before := sha256.New()
	_, _ = before.Write(line.original)
	dest := []io.Writer{before}
	var after, tail hash.Hash
	if r.Action == "update" {
		after, tail = sha256.New(), sha256.New()
		_, _ = after.Write(line.updated)
		dest = append(dest, after, tail)
	}
	if _, err := io.Copy(io.MultiWriter(dest...), reader); err != nil {
		return err
	}
	r.BeforeHash = rolloutHash(before)
	if after != nil {
		r.AfterHash, r.TailHash = rolloutHash(after), rolloutHash(tail)
		r.AfterSize = r.Size + int64(len(line.updated)-len(line.original))
	}
	return nil
}

func (m *Manager) apply(ctx context.Context, b *batch, r *Report, recheck scopeCheck) error {
	p := b.plan
	stamps := make([]string, len(p.Stores))
	for i, db := range p.Stores {
		stamps[i] = db.Stamp
		if !db.Selected {
			continue
		}
		if err := backupDatabase(ctx, db.Store.Path, backupPath(b.dir, "db", i)); err != nil {
			return err
		}
	}
	for i, l := range p.Logs {
		if l.Action == "update" {
			if err := backupRollout(ctx, l, backupPath(b.dir, "log", i)); err != nil {
				return fmt.Errorf("备份日志 %s：%w", l.ID, err)
			}
		}
	}
	if err := m.guard(ctx, p); err != nil {
		return err
	}
	if err := checkStamps(p, stamps); err != nil {
		return err
	}
	if err := checkReferences(p, false); err != nil {
		return err
	}
	d, err := recheck(ctx)
	if err != nil {
		return err
	}
	if d.ConfigFingerprint != p.ConfigHash {
		return errors.New("目标配置已变化")
	}
	for i, l := range p.Logs {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if l.Action != "update" {
			continue
		}
		b.step.LastLog = i
		if err := b.save(); err != nil {
			return err
		}
		if err := applyRollout(ctx, l, backupPath(b.dir, "log", i)); err != nil {
			return fmt.Errorf("写入日志 %s：%w", l.ID, err)
		}
		if err := m.fault("after-log"); err != nil {
			return err
		}
	}
	if err := m.commitStores(ctx, b, r, stamps); err != nil {
		return err
	}
	if err := verifySync(ctx, b, r, stamps); err != nil {
		return err
	}
	if _, err := recheck(ctx); err != nil {
		return err
	}
	return m.guard(ctx, p)
}
