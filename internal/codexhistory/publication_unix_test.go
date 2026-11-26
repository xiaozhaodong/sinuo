//go:build linux || darwin

package codexhistory

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPublicationSkipsExtendedMetadata(t *testing.T) {
	r, backup, original := publicationFixture(t, "growth")
	f, err := os.Open(r.Path)
	if err != nil {
		t.Fatal(err)
	}
	err = unix.Fsetxattr(int(f.Fd()), "user.sinuo-test", []byte("保留"), 0)
	f.Close()
	if errors.Is(err, unix.ENOTSUP) {
		t.Skip("临时文件系统不支持扩展属性")
	}
	if err != nil {
		t.Fatal(err)
	}
	p, err := inspectRollout(t.Context(), r.Home, r.ID, r.Path, r.Target, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p.Action != "skip" || !strings.Contains(p.Reason, "扩展属性") {
		t.Fatal(p.Reason)
	}
	if err := applyRollout(t.Context(), r, backup); err == nil || !strings.Contains(err.Error(), "扩展属性") {
		t.Fatal(err)
	}
	if string(readTestRollout(t, r.Path)) != string(original) {
		t.Fatal("覆盖了带扩展属性的日志")
	}
}

func TestUndoPreservesNewExtendedMetadata(t *testing.T) {
	r, backup, _ := publicationFixture(t, "zstd")
	if err := applyRollout(t.Context(), r, backup); err != nil {
		t.Fatal(err)
	}
	after := readTestRollout(t, r.Path)
	f, err := os.Open(r.Path)
	if err != nil {
		t.Fatal(err)
	}
	err = unix.Fsetxattr(int(f.Fd()), "user.sinuo-test", []byte("新属性"), 0)
	f.Close()
	if errors.Is(err, unix.ENOTSUP) {
		t.Skip("临时文件系统不支持扩展属性")
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := undoRollout(t.Context(), r, backup); err == nil || !strings.Contains(err.Error(), "扩展属性") {
		t.Fatal(err)
	}
	if string(readTestRollout(t, r.Path)) != string(after) {
		t.Fatal("撤回覆盖了修改过元数据的文件")
	}
}
