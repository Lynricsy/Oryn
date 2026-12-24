package providerrt

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
)

// 元数据丢了、磁盘还在：报告磁盘在哪，不覆盖它；state_dir 换错时不当成丢失。
func TestFCMissing(t *testing.T) {
	must := func(v *bool) func(*apigen.JobSpawnParams) {
		return func(p *apigen.JobSpawnParams) { p.MustExist = v }
	}
	c := newFCTest(t)
	c.must(fcSpawn(orbA, must(new(false))))
	disk := c.d.paths.vmDisk(orbA)
	require.NoError(t, os.WriteFile(disk, []byte("mine"), 0o600))
	c.must(Job{Op: "pause", OrbID: orbA, PauseMode: "stop"})
	spawn := func(d Driver, v *bool) string {
		_, got := spawnErr(d, fcSpawn(orbA, must(v)))
		return got
	}

	meta, err := os.ReadFile(c.d.paths.vmMeta(orbA))
	require.NoError(t, err)
	require.NoError(t, os.Remove(c.d.paths.vmMeta(orbA)))
	c.f.take()
	for _, v := range []*bool{new(true), nil} {
		assert.Equal(t, "orb_lost:disk_only", spawn(c.d, v))
	}
	assert.Empty(t, c.f.take(), "没有建盘，也没有启动")
	b, err := os.ReadFile(disk)
	require.NoError(t, err)
	assert.Equal(t, "mine", string(b))
	require.NoError(t, os.WriteFile(c.d.paths.vmMeta(orbA), meta, 0o600))
	assert.Empty(t, spawn(c.d, new(true)), "元数据补回来就能接着用")

	other := newFCTest(t)
	assert.Equal(t, "orb_unavailable:not_recorded", spawn(other.d, new(true)), "换了一个空的 state_dir")

	require.NoError(t, os.RemoveAll(c.d.paths.vmDir(orbA)))
	for _, v := range []*bool{new(true), nil} {
		assert.Equal(t, "orb_lost:missing", spawn(c.d, v))
	}
	assert.NoFileExists(t, disk)
}

// 首次创建做到一半留下的盘：重试照常能建，留下的那块挪开而不是覆盖。
func TestFCFirstCreateRetryKeepsLeftoverDisk(t *testing.T) {
	c := newFCTest(t)
	disk := c.d.paths.vmDisk(orbA)
	require.NoError(t, os.MkdirAll(filepath.Dir(disk), 0o700))
	require.NoError(t, os.WriteFile(disk, []byte("half"), 0o600))
	c.must(fcSpawn(orbA, func(p *apigen.JobSpawnParams) { p.MustExist = new(false) }))
	kept, err := filepath.Glob(disk + ".kept-*")
	require.NoError(t, err)
	require.Len(t, kept, 1)
	b, err := os.ReadFile(kept[0])
	require.NoError(t, err)
	assert.Equal(t, "half", string(b))
}

func TestProcessMissing(t *testing.T) {
	orbd := filepath.Join(t.TempDir(), "orbd")
	require.NoError(t, os.WriteFile(orbd, []byte("#!/bin/sh\nexec sleep 1000\n"), 0o755))
	root := t.TempDir()
	p := NewProcess(root, orbd, config.Docker{})
	t.Cleanup(p.Close)
	orb := ids.Orb()
	spawn := func(must *bool) string {
		_, got := spawnErr(p, spawnJob(orb, must))
		return got
	}
	assert.Equal(t, "orb_unavailable:not_recorded", spawn(new(true)))
	assert.NoDirExists(t, p.HomeDir(orb))
	require.Empty(t, spawn(new(false)))
	require.NoError(t, os.WriteFile(filepath.Join(p.HomeDir(orb), "mark"), []byte("mine"), 0o600))
	_, err := p.Exec(t.Context(), Job{Op: "pause", OrbID: orb, PauseMode: "stop"}, new(tailBuffer))
	require.NoError(t, err)

	away := root + ".away"
	require.NoError(t, os.Rename(root, away))
	assert.Equal(t, "orb_unavailable:not_recorded", spawn(new(true)), "根目录没挂上")
	require.NoError(t, os.RemoveAll(root))
	require.NoError(t, os.Rename(away, root))
	assert.Empty(t, spawn(new(true)))
	assert.FileExists(t, filepath.Join(p.HomeDir(orb), "mark"))
	_, err = p.Exec(t.Context(), Job{Op: "pause", OrbID: orb, PauseMode: "stop"}, new(tailBuffer))
	require.NoError(t, err)

	require.NoError(t, os.RemoveAll(p.orbDir(orb)))
	for _, must := range []*bool{new(true), nil} {
		assert.Equal(t, "orb_lost:missing", spawn(must))
	}
	assert.NoDirExists(t, p.HomeDir(orb))
}

func TestDispatchMissingMarkers(t *testing.T) {
	script := filepath.Join(t.TempDir(), "dispatch.sh")
	d := NewDispatch(script, config.Docker{})
	for says, want := range map[string]string{
		LostMarker:        "orb_lost:missing",
		UnavailableMarker: "orb_unavailable:runtime_unreachable",
	} {
		require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\n[ \"$ORB_MUST_EXIST\" = 1 ] || exit 0\necho "+says+"\nexit 1\n"), 0o755))
		_, got := spawnErr(d, spawnJob("orb-y", new(true)))
		assert.Equal(t, want, got)
		_, got = spawnErr(d, spawnJob("orb-y", new(false)))
		assert.Empty(t, got)
	}
}
