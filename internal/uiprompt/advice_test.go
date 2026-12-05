package uiprompt

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var twoOptions = []string{"Merge now", "Wait for Monday"}

// AskAdvice 的 5 个码各自触发（表驱动，用例照 Orca 的 bot-item-ask-advice），只取优先级最高的 Tip。
func TestAskAdviceCodes(t *testing.T) {
	longContext := strings.Repeat("Line of the background.\n", 8)
	for _, tc := range []struct {
		name    string
		comment string
		ask     *Ask
		want    []AdviceCode
	}{
		{name: "清楚的提问", ask: &Ask{Questions: []AskQuestion{{Prompt: "Merge without the review?", Options: twoOptions}}}},
		{name: "正文里的选项", comment: "Should I merge? Reply A or B.", want: []AdviceCode{AdviceProseChoices}},
		{name: "Options:", comment: "Options: merge now or wait?", want: []AdviceCode{AdviceProseChoices}},
		{name: "(recommended)", comment: "Merge now (recommended) or wait?", want: []AdviceCode{AdviceProseChoices}},
		{name: "reply with a summary 不是选项", comment: "Can you reply with a summary?"},
		{name: "没有问号", comment: "Please confirm the merge.", want: []AdviceCode{AdviceNoQuestion}},
		{name: "问号只在 URL 里", ask: &Ask{Questions: []AskQuestion{{Prompt: "See https://x.test/a?b=1", Options: twoOptions}}},
			want: []AdviceCode{AdviceNoQuestion}},
		{name: "问号只在代码里", ask: &Ask{Questions: []AskQuestion{{Prompt: "Run `ls?` now", Options: twoOptions}}},
			want: []AdviceCode{AdviceNoQuestion}},
		{name: "全角问号", ask: &Ask{Questions: []AskQuestion{{Prompt: "レビューなしでマージしますか？", Options: twoOptions}}}},
		{name: "链接结尾的问号仍是问题的", ask: &Ask{Questions: []AskQuestion{{Prompt: "合并 https://github.com/a/b/pull/1？", Options: twoOptions}}}},
		{name: "问题太长", ask: &Ask{Questions: []AskQuestion{{Prompt: strings.Repeat("word ", 30) + "?", Options: twoOptions}}},
			want: []AdviceCode{AdviceLongQuestion}},
		{name: "正文首段太长", comment: strings.Repeat("context ", 50) + "?", want: []AdviceCode{AdviceLongQuestion}},
		{name: "说明太长", ask: &Ask{Context: longContext, Questions: []AskQuestion{{Prompt: "Merge it?", Options: twoOptions}}},
			want: []AdviceCode{AdviceLongContext}},
		{name: "哈希", comment: "Merge 3f9a2c7d1e4b5a6c?", want: []AdviceCode{AdviceJargon}},
		{name: "UUID", comment: "Delete 0f8fad5b-d9cb-469f-a165-70867728950e?", want: []AdviceCode{AdviceJargon}},
		{name: "路径里的哈希不算", comment: "Delete /tmp/3f9a2c7d1e4b5a6c?"},
		{name: "代码里的哈希不算", comment: "Merge `3f9a2c7d1e4b5a6c`?"},
		{name: "连写的词两处", comment: "Is questionalreadyNeedsyou and anotherfusedwordHere ok?", want: []AdviceCode{AdviceJargon}},
		{name: "每问都有选项时说明里的选项就是按钮",
			ask: &Ask{Context: "Two ways: A) merge now, B) wait. Option B is safer (recommended).", Questions: []AskQuestion{
				{Prompt: "Merge without the review?", Options: twoOptions}, {Prompt: "Tag the release now?", Options: []string{"Yes", "No"}}}}},
		{name: "没有选项的问题仍报",
			ask:  &Ask{Context: "Two ways: A) merge now, B) wait.", Questions: []AskQuestion{{Prompt: "Merge without the review?"}}},
			want: []AdviceCode{AdviceProseChoices}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := AskAdvice(tc.comment, tc.ask)
			if tc.want == nil {
				assert.Nil(t, a)
				return
			}
			require.NotNil(t, a)
			assert.Equal(t, tc.want, a.Codes)
			assert.Contains(t, a.Tip, adviceTips[tc.want[0]])
			assert.True(t, strings.HasPrefix(a.Tip, "Posted. Tip: "))
		})
	}
}

// 优先级：prose_choices > no_question > long_question > long_context > jargon；Tip 只取第一个，Without 去掉领头的码后换成下一个。
func TestAskAdvicePriority(t *testing.T) {
	ask := &Ask{Context: strings.Repeat("Background line.\n", 8) + "Reply A or B.", Questions: []AskQuestion{
		{Prompt: "Merge 3f9a2c7d1e4b5a6c " + strings.Repeat("now ", 40)},
	}}
	a := AskAdvice("", ask)
	require.NotNil(t, a)
	assert.Equal(t, []AdviceCode{AdviceProseChoices, AdviceNoQuestion, AdviceLongQuestion, AdviceLongContext, AdviceJargon}, a.Codes)
	assert.Contains(t, a.Tip, adviceTips[AdviceProseChoices])
	b := a.Without(AdviceProseChoices)
	assert.Equal(t, []AdviceCode{AdviceNoQuestion, AdviceLongQuestion, AdviceLongContext, AdviceJargon}, b.Codes)
	assert.Contains(t, b.Tip, adviceTips[AdviceNoQuestion])
	assert.Nil(t, AskAdvice("", &Ask{Questions: []AskQuestion{{Prompt: "OK?", Options: twoOptions}}}).Without(AdviceJargon))

	// 正文模式也按同一顺序
	c := AskAdvice("Reply A or B: merge 3f9a2c7d1e4b5a6c now.", nil)
	require.NotNil(t, c)
	assert.Equal(t, []AdviceCode{AdviceProseChoices, AdviceNoQuestion, AdviceJargon}, c.Codes)
}

// MessageAdvice 只管向主人提问的正文：不提问的汇报不给 Tip；提问时不报 no_question / long_context。
func TestMessageAdvice(t *testing.T) {
	assert.Nil(t, MessageAdvice("PR #12 is merged and deployed."), "不提问")
	assert.Nil(t, MessageAdvice("Done. Want me to tag the release?"), "清楚的问题")
	assert.Nil(t, MessageAdvice("Merge 3f9a2c7d1e4b5a6c now."), "有哈希但不提问")
	a := MessageAdvice("Two ways: A) merge now, B) wait. Which one")
	require.NotNil(t, a, "选项写在正文里也算提问")
	assert.Equal(t, []AdviceCode{AdviceProseChoices}, a.Codes)
	b := MessageAdvice("Should I merge 3f9a2c7d1e4b5a6c?")
	require.NotNil(t, b)
	assert.Equal(t, []AdviceCode{AdviceJargon}, b.Codes)
	assert.Nil(t, MessageAdvice(""))
}

// 单题单选的 ask 认 recommended：显示文字加「（推荐）」，作答仍用原标签；按原标签或带标记的文字作答都认。
func TestAskRecommended(t *testing.T) {
	ans := answerer(t)
	f := raw(`{"type":"extension_ui_request","id":"q1","method":"ask","questions":[{"id":"a","question":"Merge?","options":[{"label":"Merge now"},{"label":"Wait"}],"recommended":1}]}`)
	p := Describe(f, Labels{})
	assert.Equal(t, []string{"Merge now", "Wait" + RecommendedMark}, p.Options)
	c, ok := SingleChoice(f, Labels{})
	require.True(t, ok)
	assert.Equal(t, []string{"Merge now", "Wait（推荐）"}, c.Options)
	want := `{"type":"extension_ui_response","id":"q1","answers":[{"id":"a","selectedOptions":["Wait"]}]}`
	assert.JSONEq(t, want, ans(AnswerOption(f, 1)))
	assert.JSONEq(t, want, ans(AnswerText(f, "wait")))
	assert.JSONEq(t, want, ans(AnswerText(f, "Wait（推荐）")))
	// 越界的 recommended 忽略
	g := raw(`{"type":"extension_ui_request","id":"q2","method":"ask","questions":[{"id":"a","question":"Merge?","options":[{"label":"Yes"}],"recommended":3}]}`)
	assert.Equal(t, []string{"Yes"}, Describe(g, Labels{}).Options)
}
