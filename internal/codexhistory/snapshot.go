package codexhistory

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/klauspost/compress/zstd"
)

func logStage(phase string, d time.Duration) {
	log.Printf("Codex 会话同步 %s 耗时 %s", phase, d.Round(time.Millisecond))
}

type logChange struct {
	Index            int    `json:"index"`
	Path             string `json:"path"`
	Before, After    []byte
	OldTime, NewTime time.Time
	Mode             os.FileMode
	Size             int64
}

func snapshotPath(dir string, i int) string {
	return filepath.Join(dir, fmt.Sprintf("rollout-%06d", i))
}
func copySnapshot(ctx context.Context, src, dst string) error {
	if ok, err := cloneSnapshot(src, dst); ok || err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, rolloutReader{ctx, in})
	return errors.Join(err, out.Close())
}

func readHead(ctx context.Context, path string, compressed bool) (head []byte, err error) {
	err = withLogReader(ctx, path, compressed, func(br *bufio.Reader) error { var err error; head, err = rolloutHead(br); return err })
	return
}
func headPatches(l Rollout) []bytePatch {
	n := 0
	for n < len(l.Patches) && l.Patches[n].Offset <= int64(l.HeadSize) {
		n++
	}
	return l.Patches[:n]
}
func patchedHead(data []byte, l Rollout) ([]byte, error) {
	var out bytes.Buffer
	if err := patchStream(bytes.NewReader(data), &out, headPatches(l)); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
func safeLog(l Rollout) (string, error) {
	disk, _, err := locateRolloutRef(l.Home, l.Path)
	if disk != nil {
		defer disk.root.Close()
	}
	if err != nil {
		return "", err
	}
	if disk.path() != l.Path {
		return "", errRolloutChanged
	}
	return disk.path(), nil
}
func tempFor(path string) (*os.File, error) {
	return os.CreateTemp(filepath.Dir(path), ".sinuo-sync-*")
}
func installLog(tmp, path string, mode os.FileMode, atime, mtime time.Time) error {
	if err := os.Chmod(tmp, mode.Perm()); err != nil {
		return err
	}
	if err := os.Chtimes(tmp, atime, mtime); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
func installSnapshot(ctx context.Context, src, path string, l Rollout) error {
	tmp, err := tempFor(path)
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Remove(name); err != nil {
		return err
	}
	if err = copySnapshot(ctx, src, name); err != nil {
		return err
	}
	return installLog(name, path, l.Mode, l.Atime, l.Mtime)
}
func rewriteRollout(ctx context.Context, l Rollout, head []byte, plainSize int64, mtime time.Time) error {
	disk, err := openRecordedRollout(l)
	if err != nil {
		return errors.Join(errRolloutChanged, err)
	}
	defer disk.root.Close()
	path := disk.path()
	checkSource := func() error {
		id, _, st, err := disk.metadata()
		if err != nil {
			return errors.Join(errRolloutChanged, err)
		}
		if id != l.Identity || st.Mode().Perm() != l.Mode || st.Size() != l.Size || !st.ModTime().Equal(l.Mtime) {
			return errRolloutChanged
		}
		return nil
	}
	if err := checkSource(); err != nil {
		return err
	}
	compressed := l.Format == "jsonl.zst"
	if !compressed && l.HeadGrowth == 0 {
		// 所有补丁对在同一行内抵消，在原位只覆盖受影响的字节区间。
		f, err := disk.open(os.O_RDWR)
		if err != nil {
			return err
		}
		if f.identity != l.Identity || f.info.Size() != l.Size || !f.info.ModTime().Equal(l.Mtime) {
			f.Close()
			return errRolloutChanged
		}
		for i := 0; i < len(l.Patches); {
			p := l.Patches[i]
			end := p.Offset + int64(len(p.Before))
			delta := len(p.After) - len(p.Before)
			j := i + 1
			for delta != 0 && j < len(l.Patches) {
				q := l.Patches[j]
				end = q.Offset + int64(len(q.Before))
				delta += len(q.After) - len(q.Before)
				j++
			}
			if delta != 0 {
				f.Close()
				return errors.New("不等长的日志变更")
			}
			if err := ctx.Err(); err != nil {
				f.Close()
				return err
			}
			raw := make([]byte, end-p.Offset)
			if _, err = f.ReadAt(raw, p.Offset); err != nil {
				f.Close()
				return err
			}
			patches := append([]bytePatch(nil), l.Patches[i:j]...)
			for k := range patches {
				patches[k].Offset -= p.Offset
			}
			var out bytes.Buffer
			if err = patchStream(bytes.NewReader(raw), &out, patches); err != nil {
				f.Close()
				return err
			}
			if _, err = f.WriteAt(out.Bytes(), p.Offset); err != nil {
				f.Close()
				return err
			}
			i = j
		}
		_, err = f.check(false)
		if err == nil {
			err = restoreRolloutHandleTimes(f.File, l.Atime, mtime)
		}
		return errors.Join(err, f.Close())
	}
	tmp, err := tempFor(path)
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	err = withLogReader(ctx, path, compressed, func(br *bufio.Reader) error {
		if !compressed {
			return patchStream(br, tmp, l.Patches)
		}
		enc, err := zstd.NewWriter(tmp, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedDefault))
		if err != nil {
			return err
		}
		var n byteCounter
		err = errors.Join(patchStream(io.TeeReader(br, &n), enc, l.Patches), enc.Close())
		if plainSize < 0 {
			plainSize = int64(n)
		}
		return err
	})
	if err == nil {
		err = tmp.Chmod(l.Mode.Perm())
	}
	if err == nil {
		err = restoreRolloutHandleTimes(tmp, l.Atime, mtime)
	}
	staged, statErr := tmp.Stat()
	if err == nil && !compressed {
		err = tmp.Sync()
	}
	if err = errors.Join(err, statErr, tmp.Close()); err != nil {
		return err
	}
	if compressed {
		err = withLogReader(ctx, name, true, func(br *bufio.Reader) error {
			got, err := rolloutHead(br)
			if err != nil {
				return err
			}
			if !bytes.Equal(got, head) {
				return errors.New("重压缩首行不符")
			}
			n, err := io.Copy(io.Discard, br)
			if err == nil && plainSize >= 0 && int64(len(got))+n != plainSize {
				return errors.New("重压缩后的日志总长度不符")
			}
			return err
		})
		if err != nil {
			return err
		}
	}
	if err := checkSource(); err != nil {
		return err
	}
	if err := disk.root.Rename(filepath.Base(name), disk.name); err != nil {
		return err
	}
	_, _, installed, err := disk.metadata()
	if err != nil || !os.SameFile(staged, installed) {
		return errors.Join(errRolloutChanged, err)
	}
	return nil
}

type byteCounter int64

func (n *byteCounter) Write(p []byte) (int, error) { *n += byteCounter(len(p)); return len(p), nil }

func writeChanges(dir string, fn func(*json.Encoder) error) error {
	f, err := os.CreateTemp(dir, ".changes-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	w := bufio.NewWriterSize(f, 256<<10)
	err = errors.Join(fn(json.NewEncoder(w)), w.Flush(), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "changes.jsonl"))
}
func visitChanges(b *batch, fn func(logChange, Rollout) error) error {
	f, err := os.Open(filepath.Join(b.dir, "changes.jsonl"))
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReader(f))
	for {
		var c logChange
		err := dec.Decode(&c)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if c.Index < 0 || c.Index >= len(b.plan.Logs) || b.plan.Logs[c.Index].Path != c.Path {
			return errors.New("日志变更清单无效")
		}
		if err := fn(c, b.plan.Logs[c.Index]); err != nil {
			return err
		}
	}
}
func (m *Manager) applySnapshot(ctx context.Context, b *batch, r *Report) error {
	p := b.plan
	defer m.invalidateLogs(p.Logs)
	total := r.Logs.Update
	end := m.stage("备份", total, r)
	err := func() error {
		for i, db := range p.Stores {
			if db.Selected {
				if err := backupDatabase(ctx, db.Store.Path, backupPath(b.dir, "db", i)); err != nil {
					return err
				}
			}
		}
		for i, path := range p.ConfigPaths {
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return err
			}
			if err := copySnapshot(ctx, path, filepath.Join(b.dir, fmt.Sprintf("config-%d.toml", i))); err != nil {
				return err
			}
		}
		return writeChanges(b.dir, func(enc *json.Encoder) error {
			done := 0
			for i, l := range p.Logs {
				if l.Action != "update" {
					continue
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				path, err := safeLog(l)
				if err != nil {
					return err
				}
				dst := snapshotPath(b.dir, i)
				if err := copySnapshot(ctx, path, dst); err != nil {
					return err
				}
				before, err := readHead(ctx, dst, l.Format == "jsonl.zst")
				if err != nil {
					return err
				}
				after, err := patchedHead(before, l)
				if err != nil {
					return err
				}
				if err := enc.Encode(logChange{i, l.Path, before, after, l.Mtime, l.Mtime, l.Mode, l.Size}); err != nil {
					return err
				}
				done++
				m.setProgress("备份", done, total)
			}
			return nil
		})
	}()
	if err == nil {
		err = flushSnapshotVolume(b.dir)
	}
	end()
	if err != nil {
		return err
	}
	b.step.State = "writing"
	if err = b.save(); err != nil {
		return err
	}
	end = m.stage("改数据库", len(r.Stores), r)
	for i, db := range p.Stores {
		if !db.Selected {
			continue
		}
		var n int
		n, err = changeRows(ctx, db.Store, db.Rows, p.Target, p.Blocked)
		if err != nil {
			break
		}
		for j := range r.Stores {
			if r.Stores[j].Identity == db.Store.Identity {
				r.Stores[j].Updated = n
			}
		}
		m.setProgress("改数据库", i+1, len(r.Stores))
		if err = m.fault("after-db"); err != nil {
			break
		}
		if err = m.fault("after-db-commit"); err != nil {
			break
		}
	}
	end()
	if err != nil {
		return err
	}
	end = m.stage("改日志", total, r)
	err = writeChanges(b.dir, func(enc *json.Encoder) error {
		done := 0
		return visitChanges(b, func(c logChange, l Rollout) error {
			if err := rewriteRollout(ctx, l, c.After, l.PlainSize+int64(l.HeadGrowth), l.Mtime); err != nil {
				if errors.Is(err, errRolloutChanged) {
					// 这个文件已归外部写入者所有。补偿仅恢复此前写过的日志。
					b.step.SnapshotLogLimit = &c.Index
					err = errors.Join(err, b.save())
				}
				return fmt.Errorf("%s: %w", l.ID, err)
			}
			info, err := os.Stat(c.Path)
			if err != nil {
				return err
			}
			c.Size = info.Size()
			done++
			m.setProgress("改日志", done, total)
			if err := m.fault("after-log"); err != nil {
				return err
			}
			return enc.Encode(c)
		})
	})
	end()
	if err != nil {
		return err
	}
	end = m.stage("检查", total, r)
	err = checkSnapshot(ctx, b, r, func(n int) { m.setProgress("检查", n, total) })
	end()
	return err
}
func checkSnapshot(ctx context.Context, b *batch, r *Report, progress func(int)) error {
	done := 0
	if err := visitChanges(b, func(c logChange, l Rollout) error {
		info, err := os.Stat(c.Path)
		if err != nil {
			return err
		}
		done++
		if progress != nil {
			progress(done)
		}
		if info.Size() != c.Size {
			return errRolloutChanged
		}
		head, err := readHead(ctx, c.Path, l.Format == "jsonl.zst")
		if err == nil && !bytes.Equal(head, c.After) {
			return errRolloutChanged
		}
		return err
	}); err != nil {
		return err
	}
	for i, s := range r.Stores {
		_, st, err := readStoreStatus(ctx, s.Path, b.plan.Target)
		if err != nil {
			return err
		}
		if st.Pending != 0 || st.Total != s.Total {
			return errors.New("会话库 provider 统计与预览不符")
		}
		r.Stores[i].StoreStatus = st
	}
	return nil
}
func rollbackSnapshot(ctx context.Context, b *batch) error {
	if b.step.State != "pending" {
		for i, db := range b.plan.Stores {
			if db.Selected {
				if err := copySQLiteSnapshot(ctx, backupPath(b.dir, "db", i), db.Store.Path); err != nil {
					return err
				}
			}
		}
		for i, l := range b.plan.Logs {
			if b.step.SnapshotLogLimit != nil && i >= *b.step.SnapshotLogLimit {
				break
			}
			if l.Action == "update" {
				path, err := safeLog(l)
				if err != nil {
					return err
				}
				if err = installSnapshot(ctx, snapshotPath(b.dir, i), path, l); err != nil {
					return err
				}
			}
		}
	}
	b.step.State = "rolledBack"
	return b.save()
}
