//go:build linux

package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestColdDB(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "oryn.db")
	db, err := sql.Open("sqlite", file)
	must(t, err)
	_, err = db.Exec(`CREATE TABLE goose_db_version(version_id INTEGER,is_applied INTEGER); INSERT INTO goose_db_version VALUES(202,1)`)
	must(t, err)
	must(t, db.Close())
	must(t, checkDB(dir, 202))
	if checkDB(dir, 204) == nil {
		t.Fatal("误用别的版本的备份")
	}
	must(t, os.WriteFile(file+"-wal", []byte("not checkpointed"), 0600))
	if checkDB(dir, 202) == nil {
		t.Fatal("不可忽略备份仍有的 WAL")
	}
}

func TestRefuseInsufficientSpace(t *testing.T) {
	if room(t.TempDir(), 1, 1<<62) == nil {
		t.Fatal("保留空间不足仍放行")
	}
}

func TestNoRecursiveSnapshot(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "orynd")
	must(t, os.WriteFile(f, []byte("bin"), 0600))
	c := config{Data: d, Backup: filepath.Join(d, "snapshot"), Files: []string{f}, Units: []string{"orynd.service"}, UpgradeUnit: "upgrade.service", Schema: 202, ReserveBytes: 4096}
	if c.validate() == nil {
		t.Fatal("会把备份复制进自身")
	}
}

func TestCopyPreservesLinkRatherThanTarget(t *testing.T) {
	base := t.TempDir()
	p := filepath.Join(base, "source")
	dst := filepath.Join(base, "copy")
	must(t, os.Mkdir(p, 0700))
	must(t, os.Symlink("../not-in-snapshot", filepath.Join(p, "link")))
	want, _, err := fingerprint(p)
	must(t, err)
	must(t, copyChecked(p, dst, want))
	got, err := os.Readlink(filepath.Join(dst, "link"))
	must(t, err)
	if got != "../not-in-snapshot" {
		t.Fatal(got)
	}
	must(t, os.Chmod(dst, 0755))
	actual, _, err := fingerprint(dst)
	must(t, err)
	if actual == want {
		t.Fatal("权限变化未被发现")
	}
}
