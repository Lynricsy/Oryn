package orbdrt

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 只认本线程、这一轮时间里的记录；没写完的行、别的线程、别的轮次都不算，线程号不能带出线程目录。
func TestTurnAgentWrote(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"cmd": "1\n", "sub/late": "1\n", "early": "1\n", "peer": "1\n", "torn": "1\n", "old": "1\n"})
	journal := func(thread string, lines ...string) {
		text := ""
		for _, l := range lines {
			text += l
		}
		writeFile(t, filepath.Join(f.r.home, ".oryn", "threads", thread, "s1", commitJournal), text)
	}
	line := func(at time.Time, p string) string {
		return fmt.Sprintf("{\"type\":\"change\",\"at\":%d,\"tool\":\"bash\",\"path\":%q}\n", at.UnixMilli(), f.path(p))
	}
	shoot := func(thread, phase string) {
		tree, reason := f.r.captureTree(t.Context(), f.top)
		require.Empty(t, reason)
		head, err := f.r.headMark(t.Context(), f.top)
		require.NoError(t, err)
		writeFile(t, filepath.Join(f.r.home, ".oryn", "threads", thread, "turn-segments", "t"), "one")
		require.NoError(t, f.r.saveSnapshot(t.Context(), f.top, "t", phase, tree, "", turnNote{head: head, thread: thread, segment: "one"}))
	}
	byAgent := func() map[string]bool {
		got := map[string]bool{}
		for _, it := range f.preview("t").Repos[0].Items {
			got[it.File.Path] = it.ByAgent
		}
		return got
	}

	shoot("T1", "start")
	during := time.Now().Add(time.Millisecond)
	for _, p := range []string{"cmd", "sub/late", "early", "peer", "torn"} {
		f.write(p, "2\n")
	}
	f.git("mv", "old", "new")
	time.Sleep(3 * time.Millisecond)
	shoot("T1", "end")
	journal("T1",
		line(during.Add(-time.Hour), "early"), line(during, "cmd"), line(during, "old"), line(during, "../../outside"),
		line(during.Add(time.Hour), "sub/late"), `{"type":"change","at":`)
	journal("T2", line(during, "peer"))
	assert.Equal(t, map[string]bool{"cmd": true, "new": true, "sub/late": false, "early": false, "peer": false, "torn": false}, byAgent())

	idx, err := f.r.readSnapshotIndex(t.Context(), f.top)
	require.NoError(t, err)
	s := *idx.find("t")
	later := s
	later.Turn, later.Started, later.Ended = "later", during.Add(30*time.Minute).UnixNano(), during.Add(2*time.Hour).UnixNano()
	assert.Equal(t, map[string]map[string]bool{"t": {"cmd": true, "old": true}, "later": {"sub/late": true}}, f.r.agentWrote(f.top, &s, &later))
	s.Thread = "../threads/T1"
	assert.Empty(t, f.r.agentWrote(f.top, &s))
	s.Thread = "" // 旧版本拍的没有
	assert.Empty(t, f.r.agentWrote(f.top, &s))
}
