package runnerdist

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"testing"
	"testing/fstest"
)

func gz(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFromFS(t *testing.T) {
	linux := []byte("linux orbd bytes")
	win := []byte("windows orbd bytes, longer")
	src := FromFS(fstest.MapFS{
		"orbd-windows-x64.gz": {Data: gz(t, win)},
		"orbd-linux-x64.gz":   {Data: gz(t, linux)},
		"orbd-broken-x64.gz":  {Data: []byte("not gzip")},
		"orbd-Bad_Name.gz":    {Data: gz(t, linux)},
		"other.gz":            {Data: gz(t, linux)},
		".gitkeep":            {},
	})
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	want := []Platform{
		{Platform: "linux-x64", SHA256: sum(linux), Size: int64(len(linux))},
		{Platform: "windows-x64", SHA256: sum(win), Size: int64(len(win))},
	}
	got := src.Platforms()
	if len(got) != len(want) {
		t.Fatalf("Platforms() = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Platforms()[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	rc, p, err := src.Open("windows-x64")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || !bytes.Equal(b, win) || p != want[1] {
		t.Fatalf("Open(windows-x64) = %q, %+v, %v", b, p, err)
	}

	for _, name := range []string{"darwin-arm64", "broken-x64", "../x"} {
		if _, _, err := src.Open(name); err == nil {
			t.Fatalf("Open(%q) succeeded", name)
		}
	}
	if _, _, err := src.Open("darwin-arm64"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Open(darwin-arm64) err = %v, want fs.ErrNotExist", err)
	}
}
