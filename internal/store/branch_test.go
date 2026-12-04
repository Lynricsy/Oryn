package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// MainBranchLinks 只给各主会话文件的末条带上正文：旧文件末条是迟到的 model_usage（parentId 与 activeLeafId 不同）时，
// ActiveBranch 按 activeLeafId 定该文件的叶子（同 Web 的 branchPath），而不是沿末条的 parentId 走到废弃分支。
func TestMainBranchLinksOffBranchTail(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	const th = "T-branch-links"
	require.NoError(t, s.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: th, TitleSource: "auto", State: "idle", SessionDir: "/a", CreatedAt: 1, UpdatedAt: 1}))
	for _, e := range []db.UpsertEntryParams{
		{ThreadID: th, File: "a.jsonl", EntryID: "u1", Type: "message", Payload: []byte(`{"text":"u1"}`)},
		{ThreadID: th, File: "a.jsonl", EntryID: "x1", ParentID: ptr("u1"), Type: "message", Payload: []byte(`{"text":"x1"}`)},
		{ThreadID: th, File: "a.jsonl", EntryID: "x2", ParentID: ptr("u1"), Type: "message", Payload: []byte(`{"text":"x2"}`)},
		{ThreadID: th, File: "a.jsonl", EntryID: "m", ParentID: ptr("x1"), Type: "model_usage", Payload: []byte(`{"type":"model_usage","activeLeafId":"x2"}`)},
		{ThreadID: th, File: "a/sub.jsonl", EntryID: "s1", Type: "message", Payload: []byte(`{}`)},
		{ThreadID: th, File: "b.jsonl", EntryID: "v1", Type: "message", Payload: []byte(`{"text":"v1"}`)},
	} {
		_, err := s.Q.UpsertEntry(ctx, e)
		require.NoError(t, err)
	}

	links, err := s.MainBranchLinks(ctx, th, 100)
	require.NoError(t, err)
	var withPayload []string
	for _, l := range links {
		if len(l.Payload) > 0 {
			withPayload = append(withPayload, l.EntryID)
		}
	}
	assert.Equal(t, []string{"m", "v1"}, withPayload, "只读各主会话文件末条的正文")
	var ids []string
	for _, e := range transcript.ActiveBranch(links, ptr("v1")) {
		ids = append(ids, e.EntryID)
	}
	assert.Equal(t, []string{"u1", "x2", "v1"}, ids)

	none, err := s.MainBranchLinks(ctx, "T-missing", 100)
	require.NoError(t, err)
	assert.Empty(t, none)
}
