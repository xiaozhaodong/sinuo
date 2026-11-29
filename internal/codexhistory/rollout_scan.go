package codexhistory

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"
)

// Offset 是本行修改前的绝对字节位置；后续记录靠行末空格保持等长，首行可增长。
type bytePatch struct {
	Offset        int64
	Before, After []byte
}
type scanKey struct {
	Home, Path, ID, Identity, Target string
	Size, Mtime                      int64
}
type scanSession struct {
	cache    map[scanKey]Rollout
	progress func(string, int, int)
}
type scanContextKey struct{}

func (m *Manager) scanContext(ctx context.Context) context.Context {
	if m.scans.cache == nil {
		m.scans.cache = make(map[scanKey]Rollout)
	}
	m.scans.progress = m.setProgress
	return context.WithValue(ctx, scanContextKey{}, &m.scans)
}
func (m *Manager) invalidateLogs(logs []Rollout) {
	changed := map[string]bool{}
	for _, l := range logs {
		if l.Action == "update" {
			changed[l.Path] = true
		}
	}
	for k := range m.scans.cache {
		if changed[k.Path] {
			delete(m.scans.cache, k)
		}
	}
}
func scanFrom(ctx context.Context) *scanSession {
	s, _ := ctx.Value(scanContextKey{}).(*scanSession)
	return s
}

func withLogReader(ctx context.Context, path string, compressed bool, fn func(*bufio.Reader) error) error {
	f, err := os.OpenFile(path, os.O_RDONLY|rolloutOpenFlags, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var source io.Reader = f
	if compressed {
		dec, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
		if err != nil {
			return err
		}
		defer dec.Close()
		source = dec
	}
	return fn(bufio.NewReaderSize(rolloutReader{ctx, source}, 64<<10))
}

var errNoPadding = errors.New("行尾预留空格不足，无法保持字节偏移")

func recordPatches(line []byte, offset int64, field gjson.Result, insertion int, target []byte) ([]bytePatch, error) {
	at := field.Index
	old := []byte(field.Raw)
	next := target
	if !field.Exists() {
		if insertion < 0 {
			return nil, nil
		}
		at = insertion
		next = append([]byte(`,"model_provider":`), target...)
	} else if field.Type != gjson.String && field.Type != gjson.Null {
		return nil, errRolloutMetadata
	}
	if bytes.Equal(old, next) {
		return nil, nil
	}
	end := len(line)
	if end > 0 && line[end-1] == '\n' {
		end--
		if end > 0 && line[end-1] == '\r' {
			end--
		}
	}
	delta := len(next) - len(old)
	if delta > 0 {
		padding := end - len(bytes.TrimRight(line[:end], " "))
		if offset != 0 && delta > padding {
			return nil, errNoPadding
		}
		delta = min(delta, padding)
	}
	p := []bytePatch{{offset + int64(at), old, next}}
	if delta > 0 {
		p = append(p, bytePatch{offset + int64(end-delta), bytes.Repeat([]byte(" "), delta), nil})
	} else if delta < 0 {
		p = append(p, bytePatch{offset + int64(end), nil, bytes.Repeat([]byte(" "), -delta)})
	}
	return p, nil
}

func inspectFixed(ctx context.Context, home, id, indexed, target string) (Rollout, error) {
	r := Rollout{Path: indexed, Home: home, ID: id, Target: target, Action: "skip"}
	disk, meta, err := locateRolloutRef(home, indexed)
	if disk != nil {
		defer disk.root.Close()
		r.Path = disk.path()
		r.Home = disk.home
	}
	if err != nil {
		r.Reason = rolloutOpenReason(err)
		return r, nil
	}
	r.Identity, r.Mtime, r.Atime, r.Mode, r.Size = meta.identity, meta.info.ModTime(), meta.atime, meta.info.Mode().Perm(), meta.info.Size()
	key := scanKey{home, r.Path, id, r.Identity, target, r.Size, r.Mtime.UnixNano()}
	scans := scanFrom(ctx)
	if scans != nil {
		if cached, ok := scans.cache[key]; ok {
			return cached, nil
		}
	}
	r.Format = "jsonl"
	if strings.HasSuffix(r.Path, ".zst") {
		r.Format = "jsonl.zst"
	}
	encoded, err := json.Marshal(target)
	if err != nil {
		return r, err
	}
	err = withLogReader(ctx, r.Path, r.Format == "jsonl.zst", func(br *bufio.Reader) error {
		head, err := rolloutHead(br)
		if err != nil {
			return err
		}
		// 首行是索引的身份凭证，拒绝不明确的重复键。
		data := bytes.TrimSpace(head)
		root, err := jsonObjectSpans(data)
		if err != nil || jsonString(data, root["type"]) != "session_meta" {
			return errRolloutMetadata
		}
		payload := gjson.GetBytes(head, "payload")
		if !payload.IsObject() {
			return errRolloutMetadata
		}
		if _, err = jsonObjectSpans([]byte(payload.Raw)); err != nil {
			return err
		}
		actual := gjson.GetBytes(head, "payload.id").String()
		if actual == "" || id != "" && actual != id {
			return errRolloutThreadID
		}
		r.ID = actual
		fld := gjson.GetBytes(head, "payload.model_provider")
		r.OldProvider = fld.String()
		if fld.Type != gjson.String || fld.String() != target {
			r.Patches, err = recordPatches(head, 0, fld, payload.Index+len(payload.Raw)-1, encoded)
			if err != nil {
				return err
			}
		}
		for _, p := range r.Patches {
			r.HeadGrowth += len(p.After) - len(p.Before)
		}
		if len(head)+r.HeadGrowth > maxRolloutHead {
			return errors.New("改写后的首行超过读取上限")
		}
		r.HeadSize = len(head)
		r.PlainSize = int64(len(head))
		for {
			line, e := br.ReadSlice('\n')
			// 消息和工具输出可含数百 MB 的附件。按块略过这些行，不分配整行。
			kind := gjson.GetBytes(line, "type").String()
			relevant := kind == "session_meta" || kind == "event_msg" && (gjson.GetBytes(line, "payload.type").String() == "thread_settings_applied" || !gjson.GetBytes(line, "payload.type").Exists())
			if errors.Is(e, bufio.ErrBufferFull) && (relevant || kind == "") {
				line = bytes.Clone(line)
				var rest []byte
				rest, e = br.ReadBytes('\n')
				line = append(line, rest...)
			}
			if relevant || kind == "" {
				kind = gjson.GetBytes(line, "type").String()
				var path string
				if kind == "session_meta" {
					path = "payload.model_provider"
				} else if kind == "event_msg" && gjson.GetBytes(line, "payload.type").String() == "thread_settings_applied" {
					path = "payload.thread_settings.model_provider_id"
				}
				if path != "" {
					field := gjson.GetBytes(line, path)
					if field.Exists() && field.String() != target {
						patches, err := recordPatches(line, r.PlainSize, field, -1, encoded)
						if err != nil || !json.Valid(line) {
							r.RiskyRecords++
						} else {
							r.Patches = append(r.Patches, patches...)
							r.TailUpdates++
						}
					}
				}
			}
			r.PlainSize += int64(len(line))
			for errors.Is(e, bufio.ErrBufferFull) {
				line, e = br.ReadSlice('\n')
				r.PlainSize += int64(len(line))
			}
			if e == io.EOF {
				return nil
			}
			if e != nil {
				return e
			}
		}
	})
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	if err != nil {
		r.Action = "block"
		r.Reason = fmt.Sprintf("日志无法同步：%v", err)
		r.Patches = nil
	} else if len(r.Patches) > 0 {
		r.Action = "update"
	} else {
		r.Action = "aligned"
	}
	if scans != nil {
		scans.cache[key] = r
	}
	return r, nil
}

func patchStream(src io.Reader, dst io.Writer, changes []bytePatch) error {
	var at int64
	for _, p := range changes {
		pos, old, next := p.Offset, p.Before, p.After
		if pos < at {
			return errors.New("日志变更偏移无效")
		}
		if _, err := io.CopyN(dst, src, pos-at); err != nil {
			return err
		}
		got := make([]byte, len(old))
		if _, err := io.ReadFull(src, got); err != nil {
			return err
		}
		if !bytes.Equal(got, old) {
			return fmt.Errorf("会话元数据已变化：%w", errRolloutChanged)
		}
		if _, err := dst.Write(next); err != nil {
			return err
		}
		at = pos + int64(len(old))
	}
	_, err := io.Copy(dst, src)
	return err
}

type StageProgress struct {
	Phase string `json:"phase"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

func (m *Manager) setProgress(phase string, done, total int) {
	m.progressMu.Lock()
	m.progress = StageProgress{phase, done, total}
	m.progressMu.Unlock()
}
func (m *Manager) Progress() StageProgress {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	return m.progress
}
func (m *Manager) stage(phase string, total int, r *Report) func() {
	m.setProgress(phase, 0, total)
	start := time.Now()
	return func() {
		elapsed := time.Since(start)
		if r.Timings == nil {
			r.Timings = map[string]int64{}
		}
		r.Timings[phase] += elapsed.Milliseconds()
		m.setProgress(phase, total, total)
		logStage(phase, elapsed)
	}
}

// ResetProgress 清空上一轮操作残留的阶段进度，避免新任务启动前轮询读到旧值。
func (m *Manager) ResetProgress() { m.setProgress("", 0, 0) }

// ConfigProgress 将外层配置的写入和回读也纳入同一进度。
func (m *Manager) ConfigProgress(phase string, done, total int) { m.setProgress(phase, done, total) }
