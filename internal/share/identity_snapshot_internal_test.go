package share

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 创建快照时，扫描之后、身份计算之前被改写成顾问消息的行不带出顾问头像：快照身份只认扫描时放行的内容。
// 同一范围不经快照摘要直接计算时会带出（这正是要堵住的时序缺口）。
func TestSnapshotIdentityIgnoresRowsRewrittenAfterScan(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	const tid = "T-race"
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: tid, TitleSource: "auto", State: "idle", SessionDir: "/s/" + tid}))
	seq, err := st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: tid, File: "s1.jsonl", EntryID: "c1", Type: "custom_message",
		Payload: []byte(`{"type":"custom_message","customType":"other","display":true,"content":"x"}`)})
	require.NoError(t, err)
	img := "data:image/png;base64,ADVISOR"
	require.NoError(t, st.Q.UpsertAgentAvatar(ctx, db.UpsertAgentAvatarParams{Name: advisorAgent, AvatarImage: &img, UpdatedAt: 1}))
	s := &Service{st: st}

	// 扫描：放行并记下这一行的摘要
	sc := &scope{thread: db.Thread{ID: tid}, branch: []int64{seq}, sorted: []int64{seq}, until: seq, record: map[int64][]byte{}}
	rows, err := st.Q.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: tid, Seqs: []int64{seq}})
	require.NoError(t, err)
	_, ok := sc.accept(rows[0])
	require.True(t, ok)
	scanned := sc.record[seq]

	// 扫描之后改写成顾问消息
	_, err = st.DB.ExecContext(ctx, `UPDATE entries SET payload = CAST(? AS BLOB) WHERE thread_id = ? AND entry_id = 'c1'`,
		`{"type":"custom_message","customType":"advisor","display":true,"content":"<advisory>x</advisory>"}`, tid)
	require.NoError(t, err)

	id, err := s.snapshotIdentity(ctx, sc)
	require.NoError(t, err)
	assert.Empty(t, id.Agents, "改写的行不在快照里，不带出顾问头像")
	assert.Equal(t, scanned, sc.record[seq], "身份计算不改动扫描记下的摘要")

	live, err := s.buildIdentity(ctx, sc)
	require.NoError(t, err)
	require.Len(t, live.Agents, 1, "不按扫描摘要计算时会带出")
	assert.Equal(t, advisorAgent, live.Agents[0].Name)
}
