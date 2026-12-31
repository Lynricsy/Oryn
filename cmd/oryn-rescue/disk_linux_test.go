//go:build linux

package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func requireMountID(t *testing.T) {
	t.Helper()
	var x unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, ".", 0, unix.STATX_MNT_ID_UNIQUE, &x); err != nil || x.Mask&unix.STATX_MNT_ID_UNIQUE == 0 {
		t.Skip("内核没有唯一挂载 ID，不能复用预验")
	}
}

func TestDisks(t *testing.T) {
	requireMountID(t)
	for _, kind := range []string{"unchanged", "same-size", "restore-mtime", "rename", "hardlink", "missing-record", "changed-record", "missing-disk", "wrong-copy", "wrong-candidate", "other-boot", "other-mount", "changed-list"} {
		t.Run(kind, func(t *testing.T) {
			d := t.TempDir()
			makeRef := func(name, body string) reference {
				p := filepath.Join(d, name)
				must(t, os.WriteFile(p, []byte(body), 0600))
				r := reference{Path: p, Record: p + ".json"}
				must(t, readDisk(p, r.Record))
				b, err := os.ReadFile(r.Record)
				must(t, err)
				r.Digest = digest(b)
				return r
			}
			copyBody := "old"
			if kind == "wrong-copy" {
				copyBody = "bad"
			}
			list := disks{
				Live: makeRef("live", "old"), Saved: makeRef("saved", copyBody), New: makeRef("new", "new"),
				OldSHA256: digest([]byte("old")), NewSHA256: digest([]byte("new")),
			}
			live := list.Live.Path
			switch kind {
			case "wrong-candidate":
				list.NewSHA256 = digest([]byte("other"))
			case "restore-mtime":
				info, err := os.Stat(live)
				must(t, err)
				// 先确保文件系统的 ctime 已前进，再精确恢复旧 mtime。
				must(t, os.WriteFile(live, []byte("bad"), 0600))
				for deadline := time.Now().Add(time.Second); ; {
					must(t, os.Chtimes(live, info.ModTime(), info.ModTime()))
					var s unix.Stat_t
					must(t, unix.Stat(live, &s))
					if s.Ctim.Nano() != info.ModTime().UnixNano() {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("ctime 没有前进")
					}
				}
			case "same-size", "rename":
				body := "old"
				if kind == "same-size" {
					body = "bad"
				}
				must(t, os.WriteFile(live+".next", []byte(body), 0600))
				must(t, os.Rename(live+".next", live))
			case "hardlink":
				// 即使两次操作在同一时钟刻度内，链接数也会变化。
				must(t, os.Link(live, live+".base"))
			case "missing-record":
				must(t, os.Remove(list.New.Record))
			case "changed-record":
				must(t, os.WriteFile(list.New.Record, []byte("{}"), 0600))
			case "missing-disk":
				must(t, os.Remove(list.Saved.Path))
			case "other-boot", "other-mount":
				var e evidence
				must(t, verified(list.Live.Record, list.Live.Digest, &e))
				if kind == "other-boot" {
					e.Identity.Boot = "previous"
				} else {
					e.Identity.Mount++
				}
				data, err := json.Marshal(e)
				must(t, err)
				must(t, os.WriteFile(list.Live.Record, data, 0600))
				list.Live.Digest = digest(data)
			}
			path := filepath.Join(d, "set.json")
			data, err := json.Marshal(list)
			must(t, err)
			must(t, os.WriteFile(path, data, 0600))
			if kind == "changed-list" {
				must(t, os.WriteFile(path, []byte("{}"), 0600))
			}
			err = checkDisks(path, digest(data))
			if (err == nil) != (kind == "unchanged") {
				t.Fatalf("%s: %v", kind, err)
			}
		})
	}
}

func TestChangeDuringRead(t *testing.T) {
	requireMountID(t)
	for _, change := range []string{"rewrite", "replace"} {
		t.Run(change, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "disk")
			must(t, os.WriteFile(p, []byte("abcd"), 0600))
			called := false
			_, err := measure(p, func(w io.Writer, f *os.File) (int64, error) {
				called = true
				_, err := io.CopyN(w, f, 2)
				must(t, err)
				if change == "replace" {
					must(t, os.Rename(p, p+".old"))
				}
				must(t, os.WriteFile(p, []byte("xyzw"), 0600))
				must(t, os.Chtimes(p, time.Unix(5, 0), time.Unix(5, 0)))
				n, err := io.Copy(w, f)
				return n + 2, err
			})
			if err == nil || !called {
				t.Fatal("读到一半更换内容，仍被当作完整预验")
			}
		})
	}
}
