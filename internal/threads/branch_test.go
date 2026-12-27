package threads

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

func TestMessageBranchCursorAndReply(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t, ctx, t.TempDir())
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	s := &Service{st: st}
	const id = "work"
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{
		ID: id, Kind: KindWork, State: StateIdle, TitleSource: "auto", SessionDir: "/a", CreatedAt: 1, UpdatedAt: 1,
	}))
	for _, p := range []db.UpsertEntryParams{
		{File: "a.jsonl", EntryID: "u", Type: "message", Payload: []byte(`{"message":{"role":"user","content":"first"}}`)},
		{File: "b.jsonl", EntryID: "u", Type: "message", Payload: []byte(`{"message":{"role":"user","content":"second"}}`)},
		{File: "b.jsonl", EntryID: "t", ParentID: new("u"), Type: "message", Payload: []byte(`{"message":{"role":"toolResult","content":"hidden"}}`)},
		{File: "a.jsonl", EntryID: "m", ParentID: new("u"), Type: "model_change", Payload: []byte(`{}`)},
		{File: "a.jsonl", EntryID: "reply", ParentID: new("m"), Type: "message", Payload: []byte(`{"message":{"role":"assistant","content":"answer"}}`)},
		{File: "b.jsonl", EntryID: "draft", ParentID: new("t"), Type: "message", Payload: []byte(`{"message":{"role":"assistant","content":"discarded"}}`)},
		{File: "b.jsonl", EntryID: "usage", ParentID: new("draft"), Type: "model_usage", Payload: []byte(`{"activeLeafId":"t"}`)},
	} {
		p.ThreadID = id
		_, err := st.Q.UpsertEntry(ctx, p)
		require.NoError(t, err)
	}
	b, err := s.MessageBranch(ctx, id)
	require.NoError(t, err)
	full, err := s.ActiveBranch(ctx, id)
	require.NoError(t, err)
	var seqs []int64
	for _, e := range full {
		seqs = append(seqs, e.Seq)
	}
	require.Equal(t, []int64{1, 4, 5, 2, 3}, seqs)
	require.JSONEq(t, `{"message":{"role":"assistant","content":"answer"}}`, string(full[2].Payload))
	// 外部状态须按最后一条消息判定落库延时，而不是按上一回合的回复。
	role, text, err := latest(ctx, b)
	require.NoError(t, err)
	require.Equal(t, "toolResult", role)
	require.Equal(t, "answer", text)
	role, err = b.LastRole(ctx)
	require.NoError(t, err)
	require.Equal(t, "toolResult", role)
	_, ok := b.After("b.jsonl", "draft")
	require.False(t, ok)
	for _, tc := range []struct {
		file, entry string
		want        []int64
	}{
		{"a.jsonl", "u", []int64{5, 2, 3}},
		{"a.jsonl", "m", []int64{5, 2, 3}},
		{"b.jsonl", "u", []int64{3}},
	} {
		t.Run(tc.file+"/"+tc.entry, func(t *testing.T) {
			rest, ok := b.After(tc.file, tc.entry)
			require.True(t, ok)
			var got []int64
			require.NoError(t, rest.Forward(ctx, func(e transcript.Entry) bool {
				got = append(got, e.Seq)
				return true
			}))
			require.Equal(t, tc.want, got)
		})
	}
	_, err = st.DB.ExecContext(ctx, `UPDATE threads SET leaf_entry_id = '' WHERE id = ?`, id)
	require.NoError(t, err)
	b, err = s.MessageBranch(ctx, id)
	require.NoError(t, err)
	_, ok = b.After("b.jsonl", "u")
	require.False(t, ok)
	role, text, err = latest(ctx, b)
	require.NoError(t, err)
	require.Equal(t, "assistant", role)
	require.Equal(t, "answer", text)
}

// latest 取最后一条消息的角色与最近一轮的答复。
func latest(ctx context.Context, b MessageBranch) (role, text string, err error) {
	if role, err = b.LastRole(ctx); err != nil {
		return "", "", err
	}
	answers, err := b.LastAnswers(ctx, transcript.LastTurn{})
	return role, transcript.JoinTexts(transcript.AnswerTexts(answers), 1000), err
}

// 只算活动分支上实际答过话的模型：换过模型的都在，重新生成后丢掉的那条不算。
func TestBranchModels(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t, ctx, t.TempDir())
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	s := &Service{st: st}
	const id = "work"
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{
		ID: id, Kind: KindWork, State: StateIdle, TitleSource: "auto", SessionDir: "/a", CreatedAt: 1, UpdatedAt: 1,
	}))
	reply := func(entry string, parent *string, model string) db.UpsertEntryParams {
		return db.UpsertEntryParams{ThreadID: id, File: "a.jsonl", EntryID: entry, ParentID: parent, Type: "message",
			Payload: []byte(`{"message":{"role":"assistant","content":"x","provider":"p","model":"` + model + `"}}`)}
	}
	for _, p := range []db.UpsertEntryParams{
		{ThreadID: id, File: "a.jsonl", EntryID: "u", Type: "message", Payload: []byte(`{"message":{"role":"user","content":"do it"}}`)},
		reply("dropped", new("u"), "sonnet"), reply("a", new("u"), "opus"), reply("b", new("a"), "astra"), reply("c", new("b"), "opus"),
	} {
		_, err := st.Q.UpsertEntry(ctx, p)
		require.NoError(t, err)
	}
	got, err := s.BranchModels(ctx, id)
	require.NoError(t, err)
	require.Equal(t, []string{"opus", "astra"}, got)
}
