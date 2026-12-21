package gitdiff

import (
	"testing"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func TestNULFields(t *testing.T) {
	if got := NULFields(nil); got != nil {
		t.Fatalf("NULFields(nil) = %q", got)
	}
	got := NULFields([]byte("a\x00b c\x00"))
	if len(got) != 2 || got[0] != "a" || got[1] != "b c" {
		t.Fatalf("NULFields = %q", got)
	}
}

func TestStatus(t *testing.T) {
	cases := map[byte]apigen.GitFileChangeStatus{
		'A': apigen.GitFileChangeStatusAdded,
		'D': apigen.GitFileChangeStatusDeleted,
		'R': apigen.GitFileChangeStatusRenamed,
		'U': apigen.GitFileChangeStatusConflicted,
		'X': apigen.GitFileChangeStatusModified,
	}
	for code, want := range cases {
		if got := Status(code); got != want {
			t.Errorf("Status(%q) = %s, want %s", code, got, want)
		}
	}
}

func TestParseChangesRename(t *testing.T) {
	byPath, order := ParseChanges([]byte("R100\x00a.go\x00b.go\x00"), []byte("3\t1\t\x00a.go\x00b.go\x00"))
	if len(order) != 1 || order[0] != "b.go" {
		t.Fatalf("order = %q", order)
	}
	c := byPath["b.go"]
	if c.Status != apigen.GitFileChangeStatusRenamed || c.OldPath == nil || *c.OldPath != "a.go" {
		t.Fatalf("change = %+v", c)
	}
	if c.Additions == nil || *c.Additions != 3 || c.Deletions == nil || *c.Deletions != 1 {
		t.Fatalf("lines = %v %v", c.Additions, c.Deletions)
	}
	if c.Staged != apigen.GitFileChangeStagedNone {
		t.Fatalf("staged = %s", c.Staged)
	}
}

func TestParseChangesMixed(t *testing.T) {
	ns := []byte("M\x00z.txt\x00A\x00img.png\x00D\x00old.txt\x00")
	num := []byte("2\t0\tz.txt\x00-\t-\timg.png\x000\t4\told.txt\x00")
	byPath, order := ParseChanges(ns, num)
	if want := []string{"z.txt", "img.png", "old.txt"}; len(order) != 3 || order[0] != want[0] || order[1] != want[1] || order[2] != want[2] {
		t.Fatalf("order = %q", order)
	}
	if img := byPath["img.png"]; !img.Binary || img.Additions != nil || img.Status != apigen.GitFileChangeStatusAdded {
		t.Fatalf("img = %+v", img)
	}
	if d := byPath["old.txt"]; d.Status != apigen.GitFileChangeStatusDeleted || *d.Deletions != 4 {
		t.Fatalf("old = %+v", d)
	}
}

func TestIsBinaryPatch(t *testing.T) {
	if !IsBinaryPatch([]byte("Binary files a and b differ\n")) {
		t.Fatal("binary not detected")
	}
	if IsBinaryPatch([]byte("@@ -1 +1 @@\n-Binary files a and b differ\n")) {
		t.Fatal("hunk content mistaken for binary")
	}
}

func TestCutTruncated(t *testing.T) {
	if got := string(CutTruncated([]byte("a\nb\npart"))); got != "a\nb\n" {
		t.Fatalf("CutTruncated = %q", got)
	}
	if got := CutTruncated([]byte("no newline")); got != nil {
		t.Fatalf("CutTruncated = %q", got)
	}
}

func TestParseRawNumstat(t *testing.T) {
	raw := []byte(":100644 100644 6d72975 189bb88 R076\x00a.txt\x00b.txt\x00" +
		":000000 100644 0000000 6f95fc4 A\x00bin.png\x00" +
		":100644 000000 b023018 0000000 D\x00del.txt\x00" +
		":100644 100644 5626abf 1946f04 M\x00mod.txt\x00" +
		"1\t0\t\x00a.txt\x00b.txt\x00" +
		"-\t-\tbin.png\x00" +
		"0\t1\tdel.txt\x00" +
		"2\t1\tmod.txt\x00")
	byPath, order := ParseRawNumstat(raw, 0)
	want := []string{"b.txt", "bin.png", "del.txt", "mod.txt"}
	if len(order) != len(want) {
		t.Fatalf("order = %q", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order[%d] = %q, want %q", i, order[i], want[i])
		}
	}
	if r := byPath["b.txt"]; r.Status != apigen.GitFileChangeStatusRenamed || r.OldPath == nil || *r.OldPath != "a.txt" || *r.Additions != 1 || *r.Deletions != 0 {
		t.Fatalf("rename = %+v", r)
	}
	if b := byPath["bin.png"]; !b.Binary || b.Additions != nil || b.Status != apigen.GitFileChangeStatusAdded {
		t.Fatalf("binary = %+v", b)
	}
	if d := byPath["del.txt"]; d.Status != apigen.GitFileChangeStatusDeleted || *d.Deletions != 1 {
		t.Fatalf("delete = %+v", d)
	}
	if m := byPath["mod.txt"]; m.Status != apigen.GitFileChangeStatusModified || *m.Additions != 2 || *m.Deletions != 1 {
		t.Fatalf("mod = %+v", m)
	}
}
