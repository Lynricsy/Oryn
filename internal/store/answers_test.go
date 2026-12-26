package store

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 结论离末尾很远（中间隔着一批工具结果）时照样读得到；子 agent 的条目、回退掉的分支都不算。
func TestLastAnswers(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	const th = "T-answers"
	require.NoError(t, s.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: th, TitleSource: "auto", State: "idle", SessionDir: "/a", CreatedAt: 1, UpdatedAt: 1}))
	n := 0
	prev := (*string)(nil)
	add := func(file, typ, payload string) {
		n++
		id := fmt.Sprintf("e%d", n)
		p := prev
		if file != "a.jsonl" {
			p = nil
		} else {
			prev = &id
		}
		_, err := s.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: th, File: file, EntryID: id, ParentID: p, Type: typ, Payload: []byte(payload)})
		require.NoError(t, err)
	}
	say := func(stop, text string) string {
		return fmt.Sprintf(`{"message":{"role":"assistant","stopReason":%q,"content":[{"type":"text","text":%q}]}}`, stop, text)
	}
	texts := func() []string {
		got, err := s.LastAnswers(ctx, th)
		require.NoError(t, err)
		return transcript.AnswerTexts(got)
	}
	add("a.jsonl", "message", `{"message":{"role":"user","content":"旧的"}}`)
	add("a.jsonl", "message", say("stop", "旧结论"))
	add("a.jsonl", "message", `{"message":{"role":"user","content":"修一下"}}`)
	assert.Equal(t, []string{"旧结论"}, texts(), "新的一轮还没说话时取上一轮")
	add("a.jsonl", "message", say("stop", "结论"))
	add("a.jsonl", "custom_message", `{"customType":"advisor","content":"x"}`)
	for range 100 {
		add("a.jsonl", "message", say("toolUse", "再看"))
		add("a.jsonl", "message", `{"message":{"role":"toolResult","content":[]}}`)
	}
	fork := prev
	add("a.jsonl", "message", say("stop", "回退掉的"))
	prev = fork
	add("a/sub.jsonl", "message", say("stop", "子 agent"))
	add("a.jsonl", "message", say("stop", "更正"))
	assert.Equal(t, []string{"结论", "更正"}, texts())

	add("a.jsonl", "message", `{"message":{"role":"user","content":"画一张图"}}`)
	add("a.jsonl", "message", `{"message":{"role":"assistant","stopReason":"stop","content":[{"type":"image"}]}}`)
	assert.Empty(t, texts(), "回应了却没有正文：不拿上一轮的结论顶替")
}

// 修订过的答复给出最新的一版，并进来的那段是空串；对不上的修订、别的分支上的修订都不算。
func TestRevisedAnswers(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	const th = "T-revised"
	require.NoError(t, s.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: th, TitleSource: "auto", State: "idle", SessionDir: "/a", CreatedAt: 1, UpdatedAt: 1}))
	var links []transcript.Entry
	add := func(payload string) int64 {
		id := fmt.Sprintf("e%d", len(links))
		seq, err := s.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: th, File: "a.jsonl", EntryID: id, Type: "message", Payload: []byte(payload)})
		require.NoError(t, err)
		links = append(links, transcript.Entry{Seq: seq, File: "a.jsonl", EntryID: id, Type: "message"})
		return seq
	}
	say := func(text string) int64 {
		return add(fmt.Sprintf(`{"message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":%q}]}}`, text))
	}
	revise := func(target, old, new, text string) {
		add(fmt.Sprintf(`{"message":{"role":"toolResult","toolName":"revise_answer","content":[],"details":{"revision":{"v":1,"target":%q,"answer":0,"version":2,"kind":"edits","edits":[{"start":0,"old":%q,"new":%q}],"text":%q}}}}`, target, old, new, text))
	}
	got := func() transcript.Revised {
		r, err := RevisedAnswers(ctx, s.Reader(), th, links)
		require.NoError(t, err)
		return r
	}
	add(`{"message":{"role":"user","content":"第一问"}}`)
	a, b := say("3 处"), say("补 3")
	assert.Empty(t, got())
	revise("e1", "3 处\n\n补 3", "4 处\n\n补 4", "4 处\n\n补 4")
	add(`{"message":{"role":"user","content":"第二问"}}`)
	say("5 处")
	revise("e5", "5 处", "6 处", "7 处")
	assert.Equal(t, transcript.Revised{a: "4 处\n\n补 4", b: ""}, got())

	links = links[:3]
	assert.Empty(t, got(), "回到修订之前")
}
