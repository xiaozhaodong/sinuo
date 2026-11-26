package codexhistory

// 首行原位写入及同目录替换参考 Wangnov 的 codex-threadripper v0.3.6。
// 来源 https://github.com/Wangnov/codex-threadripper/blob/v0.3.6/src/rollout.rs
// 许可见本目录的 THIRD_PARTY_NOTICES.txt。

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var errRolloutJournal = errors.New("日志备份或写入凭证无效")

type rolloutIntent struct {
	Identity string
	Hash     string
	Stage    string
	Start    int
	End      int
}

func openRecordedRollout(r Rollout) (*rolloutDisk, error) {
	disk, err := locateRollout(r.Home, r.Path)
	if err != nil {
		return nil, err
	}
	if disk.path() != r.Path || disk.home != r.Home || r.Identity == "" {
		disk.root.Close()
		return nil, errRolloutChanged
	}
	return disk, nil
}

func openRolloutBackup(path string) (*rolloutDisk, error) {
	name := filepath.Base(path)
	index, ok := strings.CutPrefix(name, "log-")
	index, suffix := strings.CutSuffix(index, ".bak")
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !ok || !suffix || len(index) < 6 || strings.Trim(index, "0123456789") != "" {
		return nil, errRolloutJournal
	}
	parent := filepath.Dir(path)
	info, err := os.Lstat(parent)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, errRolloutJournal
	}
	outer, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	current, err := outer.Lstat(".")
	if err != nil || !os.SameFile(info, current) {
		outer.Close()
		return nil, errRolloutJournal
	}
	return &rolloutDisk{name: name, root: outer}, nil
}

func (d *rolloutDisk) sync() error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := d.root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func backupRollout(ctx context.Context, r Rollout, backupPath string) (retErr error) {
	if r.Action != "update" || !validRolloutHeadSize(r.HeadSize) {
		return errRolloutJournal
	}
	disk, err := openRecordedRollout(r)
	if err != nil {
		return err
	}
	defer disk.root.Close()
	source, err := disk.open(os.O_RDONLY)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, source.finishRead()) }()
	if source.identity != r.Identity || !source.info.ModTime().Equal(r.Mtime) {
		return errRolloutChanged
	}
	backup, err := openRolloutBackup(backupPath)
	if err != nil {
		return err
	}
	defer backup.root.Close()
	output, err := backup.root.OpenFile(backup.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	input := rolloutReader{ctx, source}
	fingerprint := sha256.New()
	if r.Rewrite {
		_, err = io.Copy(io.MultiWriter(output, fingerprint), input)
	} else {
		_, err = io.CopyN(io.MultiWriter(output, fingerprint), input, int64(r.HeadSize))
		if err == nil {
			_, err = io.Copy(fingerprint, input)
		}
	}
	if err == nil && rolloutHash(fingerprint) != r.BeforeHash {
		err = errRolloutChanged
	}
	if err == nil {
		err = output.Sync()
	}
	if err := errors.Join(err, output.Close()); err != nil {
		return err
	}
	return backup.sync()
}

func verifyRollout(ctx context.Context, r Rollout, applied bool) error {
	identity, expected := r.Identity, r.BeforeHash
	if applied {
		expected = r.AfterHash
		if r.Rewrite {
			if r.run == nil || r.run.afterIdentity == "" {
				return errRolloutJournal
			}
			identity = r.run.afterIdentity
		}
	}
	disk, err := openRecordedRollout(r)
	if err != nil {
		return err
	}
	defer disk.root.Close()
	if applied {
		if err := checkRolloutForm(disk); err != nil {
			return err
		}
	}
	return checkRolloutDisk(ctx, disk, identity, expected, &r, applied)
}

func verifyAppliedRollout(ctx context.Context, r Rollout, backupPath string) error {
	backup, err := openRolloutBackup(backupPath)
	if err != nil {
		return err
	}
	defer backup.root.Close()
	intent, err := readRolloutIntent(backup, ".intent", r.AfterHash)
	if err != nil {
		return err
	}
	disk, err := openRecordedRollout(r)
	if err != nil {
		return err
	}
	defer disk.root.Close()
	if !r.Rewrite && intent.Identity != r.Identity {
		return errRolloutJournal
	}
	if err := checkRolloutForm(disk); err != nil {
		return err
	}
	if err := verifyRolloutDisk(ctx, disk, intent.Identity, r.AfterHash, &r); err != nil {
		return err
	}
	if r.run != nil {
		r.run.afterIdentity = intent.Identity
	}
	return nil
}

func verifyRolloutDisk(ctx context.Context, disk *rolloutDisk, identity, expected string, metadata *Rollout) error {
	return checkRolloutDisk(ctx, disk, identity, expected, metadata, false)
}

func checkRolloutDisk(ctx context.Context, disk *rolloutDisk, identity, expected string, metadata *Rollout, restore bool) (retErr error) {
	flags := os.O_RDONLY
	if restore && runtime.GOOS == "windows" {
		flags = os.O_RDWR
	}
	file, err := disk.open(flags)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.finishRead()) }()
	if file.identity != identity || metadata != nil && (!file.info.ModTime().Equal(metadata.Mtime) || file.info.Mode().Perm() != metadata.Mode) {
		return errRolloutChanged
	}
	if restore {
		if metadata == nil {
			return errRolloutJournal
		}
		proof, err := hashForPublication(ctx, file)
		if err != nil {
			return err
		}
		return publishRollout(ctx, *metadata, disk, func() error {
			if err := proof.verify(expected); err != nil {
				return err
			}
			return restoreRolloutTimes(file.File, *metadata)
		})
	}
	digest, err := rolloutFileDigest(ctx, file)
	if err != nil {
		return err
	}
	if digest != expected || expected == "" {
		return errRolloutChanged
	}
	return nil
}

func rolloutFileDigest(ctx context.Context, reader io.Reader) (string, error) {
	fingerprint := sha256.New()
	_, err := io.Copy(fingerprint, rolloutReader{ctx, reader})
	return rolloutHash(fingerprint), err
}

func applyRollout(ctx context.Context, r Rollout, backupPath string) error {
	if r.Action != "update" || !validRolloutHeadSize(r.HeadSize) {
		return errRolloutJournal
	}
	disk, err := openRecordedRollout(r)
	if err != nil {
		return err
	}
	defer disk.root.Close()
	backup, err := openRolloutBackup(backupPath)
	if err != nil {
		return err
	}
	defer backup.root.Close()
	if r.Rewrite {
		return applyReplacementRollout(ctx, r, disk, backup)
	}
	line, err := loadRolloutBackupLine(backup, r)
	if err != nil {
		return err
	}
	start, end := changedRolloutBytes(line.original, line.updated)
	intent := rolloutIntent{Identity: r.Identity, Hash: r.AfterHash, Start: start, End: end}
	if err := writeRolloutIntent(backup, ".intent", intent); err != nil {
		return err
	}
	return writeRolloutWindow(ctx, disk, r, r.BeforeHash, start, line.updated[start:end], true)
}

func applyReplacementRollout(ctx context.Context, r Rollout, disk, backup *rolloutDisk) error {
	before, err := backup.open(os.O_RDONLY)
	if err != nil {
		return err
	}
	defer before.Close()
	digest, err := rolloutFileDigest(ctx, before)
	if err != nil || digest != r.BeforeHash {
		return errors.Join(errRolloutJournal, err)
	}
	if _, err := before.Seek(0, io.SeekStart); err != nil {
		return err
	}
	input := bufio.NewReader(rolloutReader{ctx, before})
	content, err := readRolloutContent(ctx, input, r)
	if err != nil || content.line.updated == nil || len(content.line.original) != r.HeadSize || content.line.paginated && len(content.line.updated) != r.HeadSize {
		return errors.Join(errRolloutJournal, err)
	}
	var replacement io.Reader = io.MultiReader(bytes.NewReader(content.line.updated), input)
	if r.Format == "jsonl.zst" {
		raw, err := encodeRollout(ctx, content.line.updated, content.tail)
		if err != nil {
			return err
		}
		replacement = bytes.NewReader(raw)
	}
	stage, err := createRolloutStage(ctx, disk, r, replacement, r.AfterHash)
	if err != nil {
		return err
	}
	defer removeRolloutStage(disk, stage)
	if err := writeRolloutIntent(backup, ".intent", stage); err != nil {
		return err
	}
	if err := installRolloutStage(ctx, r, disk, stage, r.Identity, r.BeforeHash, true); err != nil {
		return err
	}
	if r.run != nil {
		r.run.afterIdentity = stage.Identity
	}
	return nil
}

func validRolloutHeadSize(size int) bool {
	return size >= 1 && size <= maxRolloutHead
}

func loadRolloutBackupLine(backup *rolloutDisk, r Rollout) (rolloutLine, error) {
	file, err := backup.open(os.O_RDONLY)
	if err != nil {
		return rolloutLine{}, err
	}
	defer file.Close()
	if !validRolloutHeadSize(r.HeadSize) || file.info.Size() != int64(r.HeadSize) {
		return rolloutLine{}, errRolloutJournal
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(r.HeadSize)+1))
	if err != nil || len(data) != r.HeadSize || rolloutBytesHash(data) != r.HeadHash {
		return rolloutLine{}, errors.Join(errRolloutJournal, err)
	}
	line, err := parseRolloutLine(data, r.ID, r.Target)
	if err != nil || line.provider != r.OldProvider || len(line.updated) != r.HeadSize {
		return rolloutLine{}, errors.Join(errRolloutJournal, err)
	}
	return line, nil
}

func changedRolloutBytes(original, updated []byte) (int, int) {
	start, end := 0, len(original)
	for start < end && original[start] == updated[start] {
		start++
	}
	for end > start && original[end-1] == updated[end-1] {
		end--
	}
	return start, end
}

func writeRolloutWindow(ctx context.Context, disk *rolloutDisk, r Rollout, expectedHash string, start int, data []byte, checkMtime bool) (retErr error) {
	file, err := disk.open(os.O_RDWR)
	if err != nil {
		return err
	}
	wrote := false
	defer func() {
		if wrote {
			retErr = errors.Join(retErr, file.Close())
		} else {
			retErr = errors.Join(retErr, file.finishRead())
		}
	}()
	if file.identity != r.Identity || checkMtime && !file.info.ModTime().Equal(r.Mtime) || file.info.Mode().Perm() != r.Mode {
		return errRolloutChanged
	}
	proof, err := hashForPublication(ctx, file)
	if err != nil {
		return err
	}
	if len(data) == 0 || start < 0 || start+len(data) > r.HeadSize {
		return errRolloutJournal
	}
	return publishRollout(ctx, r, disk, func() error {
		if err := proof.verify(expectedHash); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		wrote = true
		if n, err := file.WriteAt(data, int64(start)); err != nil || n != len(data) {
			return errors.Join(io.ErrShortWrite, err)
		}
		if err := file.Sync(); err != nil {
			return err
		}
		if _, err := file.check(false); err != nil {
			return err
		}
		return restoreRolloutTimes(file.File, r)
	})
}

func restoreRolloutTimes(file *os.File, r Rollout) error {
	if err := restoreRolloutHandleTimes(file, r.Atime, r.Mtime); err != nil {
		return fmt.Errorf("恢复日志时间失败: %w", err)
	}
	return file.Sync()
}

func writeRolloutIntent(backup *rolloutDisk, suffix string, intent rolloutIntent) error {
	file, err := backup.root.OpenFile(backup.name+suffix, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(file).Encode(intent)
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return backup.sync()
}

func readRolloutIntent(backup *rolloutDisk, suffix, hash string) (rolloutIntent, error) {
	var intent rolloutIntent
	record := *backup
	record.name += suffix
	file, err := record.open(os.O_RDONLY)
	if err != nil {
		return intent, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &intent) != nil || intent.Hash != hash || intent.Identity == "" {
		return intent, errors.Join(errRolloutJournal, err)
	}
	return intent, nil
}

func createRolloutStage(ctx context.Context, disk *rolloutDisk, r Rollout, input io.Reader, digest string) (intent rolloutIntent, retErr error) {
	name := ".sinuo-rollout-" + rand.Text() + ".tmp"
	stage := *disk
	stage.name = name
	file, err := stage.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return rolloutIntent{}, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return rolloutIntent{}, err
	}
	defer func() {
		// Chtimes 在部分文件系统上可能改变创建时间，清理失败的阶段文件时核对打开的 inode。
		if retErr != nil {
			if current, err := stage.root.Lstat(name); err == nil && os.SameFile(info, current) {
				stage.root.Remove(name)
			}
		}
	}()
	_, _, namedInfo, err := stage.metadata()
	if err != nil || !os.SameFile(info, namedInfo) {
		file.Close()
		return rolloutIntent{}, errors.Join(errRolloutChanged, err)
	}
	fingerprint := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, fingerprint), rolloutReader{ctx, input})
	if err == nil && rolloutHash(fingerprint) != digest {
		err = errRolloutJournal
	}
	if err == nil {
		err = file.Chmod(r.Mode)
	}
	if err == nil {
		err = restoreRolloutTimes(file, r)
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return rolloutIntent{}, err
	}
	identity, _, namedInfo, err := stage.metadata()
	if err != nil || !os.SameFile(info, namedInfo) {
		return rolloutIntent{}, errors.Join(errRolloutChanged, err)
	}
	if err := syncPublicationDirectory(disk); err != nil {
		return rolloutIntent{}, err
	}
	return rolloutIntent{Identity: identity, Hash: digest, Stage: name}, nil
}

func rolloutStage(disk *rolloutDisk, intent rolloutIntent) (*rolloutDisk, error) {
	name := intent.Stage
	if !strings.HasPrefix(name, ".sinuo-rollout-") || !strings.HasSuffix(name, ".tmp") || name != filepath.Base(name) || strings.ContainsAny(name, `\/:`) {
		return nil, errRolloutJournal
	}
	stage := *disk
	stage.name = name
	return &stage, nil
}

func removeRolloutStage(disk *rolloutDisk, intent rolloutIntent) {
	stage, err := rolloutStage(disk, intent)
	if err != nil {
		return
	}
	identity, _, _, err := stage.metadata()
	if err == nil && identity == intent.Identity {
		stage.root.Remove(stage.name)
	}
}

func installRolloutStage(ctx context.Context, r Rollout, disk *rolloutDisk, intent rolloutIntent, expectedIdentity, expectedHash string, forward bool) error {
	stage, err := rolloutStage(disk, intent)
	if err != nil {
		return err
	}
	dest, err := stage.open(os.O_RDONLY)
	if err != nil {
		return err
	}
	defer dest.Close()
	source, err := disk.open(os.O_RDONLY)
	if err != nil {
		return err
	}
	defer source.Close()
	if dest.identity != intent.Identity || source.identity != expectedIdentity || source.info.Mode().Perm() != r.Mode || dest.info.Mode().Perm() != r.Mode ||
		forward && !source.info.ModTime().Equal(r.Mtime) {
		return errRolloutChanged
	}
	original, err := hashForPublication(ctx, source)
	if err != nil {
		return err
	}
	replacement, err := hashForPublication(ctx, dest)
	if err != nil {
		return err
	}
	return publishRollout(ctx, r, disk, func() error {
		if err := original.verify(expectedHash); err != nil {
			return err
		}
		if err := replacement.verify(intent.Hash); err != nil {
			return err
		}
		before, err := replacementMetadata(source.File)
		if err != nil {
			return err
		}
		after, err := replacementMetadata(dest.File)
		if err != nil {
			return err
		}
		if before != after {
			return errors.New("阶段文件未保留日志访问权限")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return disk.root.Rename(stage.name, disk.name)
	})
}
