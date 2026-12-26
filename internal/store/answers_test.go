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
