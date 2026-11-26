package codexhistory

// Rollout 首行检查、等长写入、传统日志年龄保护参考 Wangnov 的 codex-threadripper v0.3.6。
// 来源 https://github.com/Wangnov/codex-threadripper/blob/v0.3.6/src/rollout.rs
// 许可见本目录的 THIRD_PARTY_NOTICES.txt。

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const rolloutGrowthMinAge = time.Minute

// Rollout 存放预检和批次恢复所需的元数据。原首行或消息只保存在私有备份文件中。
type Rollout struct {
	Path        string
	Identity    string
	ID          string
	OldProvider string
	Action      string
	Reason      string
	BeforeHash  string
	AfterHash   string
	Format      string
	Home        string
	Target      string
	Atime       time.Time
	Mtime       time.Time
	Mode        os.FileMode
	Size        int64
	AfterSize   int64
	HeadSize    int
	HeadHash    string
	TailHash    string
	Rewrite     bool
	Writers     []writerBinary `json:"writers,omitempty"`

	run *rolloutRun
}

type rolloutRun struct {
	afterIdentity string
	guard         func(context.Context) error
}

type rolloutReader struct {
	ctx context.Context
	r   io.Reader
}

func (r rolloutReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(data)
}

type rolloutContent struct {
	line rolloutLine
	raw  []byte // 仅压缩日志使用，明文日志的正文以流处理。
	tail []byte // 解压后的首行之后的字节。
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
	if r.Action == "update" {
		_, err := publicationIDs(r)
		if err == nil {
			err = checkRolloutForm(disk)
		}
		if err == nil && r.Rewrite {
			_, err = replacementMetadata(file.File)
		}
		if err != nil {
			r.Action, r.Reason, r.Rewrite = "skip", "无法安全发布日志："+err.Error(), false
		}
	}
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
	case !line.canGrow:
		return "skip", "无法确认日志是否使用字节偏移，跳过增长改写"
	case modified.IsZero() || now.Sub(modified) < rolloutGrowthMinAge:
		return "skip", "文件最近修改或时间不可确认，跳过增长改写"
	default:
		return "update", ""
	}
}

func readRolloutContent(ctx context.Context, reader *bufio.Reader, r Rollout) (rolloutContent, error) {
	var content rolloutContent
	if r.Format == "jsonl.zst" {
		raw, err := io.ReadAll(io.LimitReader(reader, maxCompressedRollout+1))
		if err != nil {
			return content, err
		}
		decoded, err := decodeRollout(ctx, raw)
		if err != nil {
			return content, err
		}
		content.raw = raw
		breakAt := bytes.IndexByte(decoded, '\n')
		if breakAt < 0 {
			breakAt = len(decoded) - 1
		}
		if breakAt < 0 || breakAt >= maxRolloutHead {
			return content, errRolloutMetadata
		}
		content.tail = decoded[breakAt+1:]
		content.line, err = parseRolloutLine(decoded[:breakAt+1], r.ID, r.Target)
		return content, err
	}
	head, err := rolloutHead(reader)
	if err != nil {
		return content, err
	}
	content.line, err = parseRolloutLine(head, r.ID, r.Target)
	return content, err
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

func rolloutHash(h hash.Hash) string {
	return hex.EncodeToString(h.Sum(nil))
}

func rolloutBytesHash(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

var (
	errAbsentRolloutPath = errors.New("索引日志路径为空")
	errUnsafeRolloutPath = errors.New("日志路径超出或不属于 Codex 会话目录")
	errUnsafeRolloutFile = errors.New("日志不是可安全操作的单链接普通文件")
	errRolloutChanged    = errors.New("日志已被替换或内容已变化")
)

func rolloutOpenReason(err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "日志未找到，续聊未验证"
	case errors.Is(err, errAbsentRolloutPath):
		return errAbsentRolloutPath.Error()
	case errors.Is(err, errUnsafeRolloutPath):
		return errUnsafeRolloutPath.Error()
	case errors.Is(err, errUnsafeRolloutFile):
		return errUnsafeRolloutFile.Error()
	default:
		return "无法读取日志或确认文件身份"
	}
}

type rolloutDisk struct {
	home string
	name string
	root *os.Root // 已打开的会话所在目录，文件操作仅使用目录内的单段名称。
}

type rolloutRefMetadata struct {
	identity string
	atime    time.Time
	info     os.FileInfo
}

func locateRolloutRef(home, indexedPath string) (*rolloutDisk, rolloutRefMetadata, error) {
	if indexedPath == "" {
		return nil, rolloutRefMetadata{}, errAbsentRolloutPath
	}
	disk, err := locateRollout(home, indexedPath)
	if err != nil {
		return nil, rolloutRefMetadata{}, err
	}
	identity, atime, info, err := disk.metadata()
	if errors.Is(err, os.ErrNotExist) && strings.HasSuffix(disk.name, ".jsonl") {
		disk.name += ".zst"
		identity, atime, info, err = disk.metadata()
	}
	return disk, rolloutRefMetadata{identity: identity, atime: atime, info: info}, err
}

func resolveRolloutRef(home, indexedPath string) (path, identity string, size int64, mtime time.Time, reason string) {
	path = indexedPath
	disk, metadata, err := locateRolloutRef(home, indexedPath)
	if disk != nil {
		defer disk.root.Close()
		path = disk.path()
	}
	if err != nil {
		reason = rolloutOpenReason(err)
		if metadata.info == nil {
			return path, "", 0, time.Time{}, reason
		}
	}
	return path, metadata.identity, metadata.info.Size(), metadata.info.ModTime(), reason
}

func locateRollout(home, indexedPath string) (disk *rolloutDisk, err error) {
	if home == "" || strings.ContainsRune(indexedPath, '\x00') || !utf8.ValidString(indexedPath) {
		return nil, errUnsafeRolloutPath
	}
	for _, part := range strings.Split(filepath.ToSlash(indexedPath), "/") {
		if part == ".." {
			return nil, errUnsafeRolloutPath
		}
	}
	inputHome, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(inputHome)
	if err != nil {
		return nil, err
	}
	rel := indexedPath
	if filepath.IsAbs(indexedPath) {
		rel, err = rolloutRelativePath(inputHome, canonical, indexedPath)
		if err != nil {
			return nil, err
		}
	}
	if !filepath.IsLocal(rel) {
		return nil, errUnsafeRolloutPath
	}
	parts := strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/")
	if len(parts) < 2 || parts[0] != "sessions" && parts[0] != "archived_sessions" {
		return nil, errUnsafeRolloutPath
	}
	name := parts[len(parts)-1]
	if strings.ContainsAny(name, `\:`) || !strings.HasSuffix(name, ".jsonl") && !strings.HasSuffix(name, ".jsonl.zst") {
		return nil, errUnsafeRolloutPath
	}
	base, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	var relativeDir string
	for _, part := range parts[:len(parts)-1] {
		relativeDir = filepath.Join(relativeDir, part)
		info, err := base.Lstat(relativeDir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errUnsafeRolloutPath
		}
	}
	parent, err := base.OpenRoot(relativeDir)
	if err != nil {
		return nil, err
	}
	actualParent, err := filepath.EvalSymlinks(parent.Name())
	if err != nil || actualParent != parent.Name() {
		parent.Close()
		return nil, errUnsafeRolloutPath
	}
	return &rolloutDisk{home: canonical, name: name, root: parent}, nil
}

func rolloutRelativePath(home, canonical, indexedPath string) (string, error) {
	for _, root := range []string{home, canonical} {
		if rel, err := filepath.Rel(root, indexedPath); err == nil && filepath.IsLocal(rel) {
			return rel, nil
		}
	}
	// 例如 macOS 可以将 /var 记录在索引中，而探测返回 /private/var。
	// 仅解析可能的 home 别名，不解析 sessions 或其内部的路径。
	for dir := filepath.Dir(indexedPath); filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		if name := filepath.Base(dir); name != "sessions" && name != "archived_sessions" {
			continue
		}
		ancestor := filepath.Dir(dir)
		if checked, err := filepath.EvalSymlinks(ancestor); err == nil && checked == canonical {
			return filepath.Rel(ancestor, indexedPath)
		}
	}
	return "", errUnsafeRolloutPath
}

func (d *rolloutDisk) path() string {
	return filepath.Join(d.root.Name(), d.name)
}

func (d *rolloutDisk) metadata() (string, time.Time, os.FileInfo, error) {
	info, err := d.root.Lstat(d.name)
	if err != nil {
		return "", time.Time{}, nil, err
	}
	if !info.Mode().IsRegular() || info.Mode() != info.Mode().Perm() {
		return "", time.Time{}, nil, errUnsafeRolloutFile
	}
	identity, atime, namedInfo, err := fileMetadata(d.path())
	if err != nil {
		return "", time.Time{}, nil, err
	}
	if identity == "" || !os.SameFile(info, namedInfo) {
		return "", time.Time{}, nil, errRolloutChanged
	}
	links, err := fileLinkCount(d.path(), namedInfo)
	if err != nil {
		return "", time.Time{}, nil, err
	}
	if links != 1 {
		// 可凭身份合并这个日志例外；每个打开、备份与写入入口仍须拒绝它。
		return identity, atime, namedInfo, errUnsafeRolloutFile
	}
	return identity, atime, namedInfo, nil
}

type rolloutFile struct {
	*os.File
	disk     *rolloutDisk
	identity string
	info     os.FileInfo
}

func (d *rolloutDisk) open(flag int) (*rolloutFile, error) {
	identity, _, info, err := d.metadata()
	if err != nil {
		return nil, err
	}
	file, err := d.root.OpenFile(d.name, flag|rolloutOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	opened := &rolloutFile{File: file, disk: d, identity: identity, info: info}
	if _, err := opened.check(true); err != nil {
		file.Close()
		return nil, err
	}
	return opened, nil
}

func (f *rolloutFile) check(sameState bool) (time.Time, error) {
	identity, atime, namedInfo, err := f.disk.metadata()
	if err != nil {
		return time.Time{}, err
	}
	openedInfo, err := f.Stat()
	if err != nil {
		return time.Time{}, err
	}
	if identity != f.identity || !os.SameFile(namedInfo, openedInfo) || !os.SameFile(f.info, namedInfo) || !sameRolloutState(namedInfo, openedInfo) {
		return time.Time{}, errRolloutChanged
	}
	if f.info.Size() != namedInfo.Size() || f.info.Mode() != namedInfo.Mode() || sameState && !f.info.ModTime().Equal(namedInfo.ModTime()) {
		return time.Time{}, errRolloutChanged
	}
	return atime, nil
}

func sameRolloutState(a, b os.FileInfo) bool {
	return a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}

func (f *rolloutFile) finishRead() error {
	_, err := f.check(true)
	return errors.Join(err, f.Close())
}
