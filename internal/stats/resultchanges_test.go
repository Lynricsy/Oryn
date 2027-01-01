package stats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	snapshotEmpty   = `{"available":true,"files":[],"truncated":false}`
	snapshotMissing = `{"available":false,"reason":"missing"}`
	snapshotOne     = `{"available":true,"files":[{"path":"a","status":"added","binary":false,"staged":"none","additions":5,"deletions":0}],"truncated":false}`
)

type rangeOrbs struct {
	*fakeOrbs
	supported bool
}

func (o rangeOrbs) HasFeature(id, feature string) bool {
	return o.supported && id == "orb-1" && feature == "snapshot-range"
}

func TestResultChangesRange(t *testing.T) {
	o := &fakeOrbs{status: `{"available":true,"truncated":false,"files":[
		{"path":"x","status":"renamed","oldPath":"old","binary":false,"staged":"none","additions":2,"deletions":3},
		{"path":"y","status":"modified","binary":true,"staged":"none","additions":9,"deletions":8},
		{"path":"z","status":"deleted","binary":false,"staged":"none"}]}`,
		mountStatus: map[string]string{"core": snapshotOne},
	}
	f, s := commitFixture(t, o, nil)
	s.orbs = rangeOrbs{o, true}
	f.exec(`UPDATE threads SET cwd = '/home/me/app' WHERE id = 'W'`)
	f.exec(`INSERT INTO projects (id, name, created_at, updated_at, archived_at) VALUES ('prj_c', 'gamma', 1, 1, NULL), ('prj_d', 'delta', 1, 1, 2)`)
	f.exec(`INSERT INTO orb_repos (orb_id, project_id, mount_name, state, created_at) VALUES
		('orb-1', 'prj_b', 'core', 'ready', 1), ('orb-1', 'prj_c', 'c', 'pending', 1), ('orb-1', 'prj_d', 'd', 'ready', 1)`)

	changes, files := s.ResultChanges(f.ctx, "W", "first", "last")
	assert.Equal(t, &apigen.ThreadResultChanges{Files: 4, Additions: 7, Deletions: 3}, changes)
	assert.Equal(t, []apigen.ThreadResultFile{
		{Path: "x", Status: "renamed", OldPath: new("old"), Additions: new(2), Deletions: new(3)},
		{Path: "y", Status: "modified", Binary: true},
		{Path: "z", Status: "deleted"},
		{Path: "a", Status: "added", Mount: new("core"), Additions: new(5), Deletions: new(0)},
	}, files)
	assert.Equal(t, []string{"orb-1 git wake=0"}, o.ensures)
	assert.Equal(t, []string{"orb-1 /git/snapshot-diff?from=first&turn=last", "orb-1 /git/snapshot-diff?from=first&mount=core&turn=last"}, o.requests())
	assert.Equal(t, []string{"/home/me/app", ""}, o.workdirs)
}

func TestResultChangesUnavailable(t *testing.T) {
	o := &fakeOrbs{status: snapshotEmpty}
	f, s := commitFixture(t, o, nil)
	unavailable := func(from string) {
		t.Helper()
		changes, files := s.ResultChanges(f.ctx, "W", from, "last")
		assert.Nil(t, changes)
		assert.Nil(t, files)
	}
	unavailable("")
	unavailable("first")
	s.orbs = rangeOrbs{o, false}
	unavailable("first") // 旧 orbd 忽略 from，不能拿最后一轮充数。
	o.ensureErr = errors.New("asleep")
	unavailable("last")
	require.Empty(t, o.requests())
	o.ensureErr = nil
	changes, files := s.ResultChanges(f.ctx, "W", "last", "last")
	assert.Equal(t, &apigen.ThreadResultChanges{}, changes)
	assert.Equal(t, []apigen.ThreadResultFile{}, files)
	assert.Equal(t, []string{"orb-1 /git/snapshot-diff?turn=last"}, o.requests())

	o.status = snapshotMissing
	unavailable("last")
	f.exec(`INSERT INTO orb_repos (orb_id, project_id, mount_name, state, created_at) VALUES ('orb-1', 'prj_b', 'core', 'ready', 1)`)
	o.mountStatus = map[string]string{"core": snapshotOne}
	changes, files = s.ResultChanges(f.ctx, "W", "last", "last")
	assert.Equal(t, &apigen.ThreadResultChanges{Files: 1, Additions: 5}, changes)
	require.Len(t, files, 1)
	assert.Equal(t, new("core"), files[0].Mount)

	// 关联仓库取不到时，主仓库的数字也不能留下。
	o.status = snapshotOne
	for _, reason := range []string{"missing", "timeout", "too_many_files", "misaligned", "git_error"} {
		t.Run(reason, func(t *testing.T) {
			o.mountStatus["core"] = `{"available":false,"reason":"` + reason + `"}`
			changes, files := s.ResultChanges(f.ctx, "W", "last", "last")
			assert.Nil(t, changes)
			assert.Nil(t, files)
		})
	}
	o.mountStatus["core"] = `{"available":true}`
	unavailable("last")
}

func TestResultChangesLimit(t *testing.T) {
	o := &fakeOrbs{mountStatus: map[string]string{"core": snapshotOne}}
	f, s := commitFixture(t, o, nil)
	f.exec(`INSERT INTO orb_repos (orb_id, project_id, mount_name, state, created_at) VALUES ('orb-1', 'prj_b', 'core', 'ready', 1)`)
	list := make([]apigen.GitFileChange, 501)
	for i := range list {
		list[i] = apigen.GitFileChange{Path: fmt.Sprintf("%03d", i), Status: "modified", Staged: "none", Additions: new(1), Deletions: new(2)}
	}
	for _, truncated := range []bool{false, true} {
		t.Run(fmt.Sprintf("truncated=%t", truncated), func(t *testing.T) {
			b, err := json.Marshal(apigen.GitSnapshotDiff{Available: true, Files: &list, Truncated: &truncated})
			require.NoError(t, err)
			o.status = string(b)
			changes, files := s.ResultChanges(f.ctx, "W", "one", "one")
			want := &apigen.ThreadResultChanges{Files: 502, Additions: 506, Deletions: 1002}
			if truncated {
				want.AtLeast = new(true)
			}
			assert.Equal(t, want, changes)
			require.Len(t, files, 500)
			assert.Equal(t, "000", files[0].Path)
			assert.Equal(t, "499", files[499].Path)
		})
	}
}

type timedSnapshotOrbs struct {
	*fakeOrbs
	start      time.Time
	latency    time.Duration
	incomplete int
	attempts   []time.Duration
}

func (o *timedSnapshotOrbs) Do(ctx context.Context, id string, req *http.Request) (*http.Response, error) {
	o.attempts = append(o.attempts, time.Since(o.start))
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(o.latency):
	}
	o.status = snapshotOne
	if len(o.attempts) <= o.incomplete {
		o.status = `{"available":false,"reason":"incomplete"}`
	}
	return o.fakeOrbs.Do(ctx, id, req)
}

func TestResultChangesRetryAndTimeout(t *testing.T) {
	f, s := commitFixture(t, &fakeOrbs{}, nil)
	const sec = time.Second
	for _, tc := range []struct {
		name       string
		incomplete int
		latency    time.Duration
		attempts   []time.Duration
		elapsed    time.Duration
		ready      bool
	}{
		{"收拍确认", 3, 0, []time.Duration{0, sec, 3 * sec, 7 * sec}, 7 * sec, true},
		{"重试耗尽", 4, 0, []time.Duration{0, sec, 3 * sec, 7 * sec}, 7 * sec, false},
		{"单次超时", 0, 11 * sec, []time.Duration{0}, 10 * sec, false},
		{"总计超时", 3, 8 * sec, []time.Duration{0, 9 * sec, 19 * sec}, 30 * sec, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				o := &timedSnapshotOrbs{fakeOrbs: &fakeOrbs{}, start: time.Now(), latency: tc.latency, incomplete: tc.incomplete}
				s.orbs = o
				changes, files := s.ResultChanges(f.ctx, "W", "one", "one")
				if tc.ready {
					assert.Equal(t, &apigen.ThreadResultChanges{Files: 1, Additions: 5}, changes)
					assert.Len(t, files, 1)
				} else {
					assert.Nil(t, changes)
					assert.Nil(t, files)
				}
				assert.Equal(t, tc.attempts, o.attempts)
				assert.Equal(t, tc.elapsed, time.Since(o.start))
			})
		})
	}
}
