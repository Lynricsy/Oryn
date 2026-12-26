package transcript

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type answerCase struct {
	Name     string            `json:"name"`
	Messages []json.RawMessage `json:"messages"`
	Answers  []struct {
		Index      int  `json:"index"`
		Supplement bool `json:"supplement"`
		// Text 是修订后的正文；没写时不核对
		Text string `json:"text"`
	} `json:"answers"`
}

// entry 把一条消息写成落盘的条目：custom 消息落盘为 custom_message。
func (c answerCase) entry(t *testing.T, i int) Entry {
	t.Helper()
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(c.Messages[i], &m))
	if string(m["role"]) == `"custom"` {
		return Entry{Seq: int64(i), Type: "custom_message", Payload: c.Messages[i]}
	}
	payload, err := json.Marshal(map[string]json.RawMessage{"message": c.Messages[i]})
	require.NoError(t, err)
	return Entry{Seq: int64(i), Type: "message", Payload: payload}
}

// 用例与 web/src/lib/answers.test.ts 共用。落盘条目正着读、倒着读，结果都一样。
func TestAnswers(t *testing.T) {
	raw, err := os.ReadFile("testdata/answers.json")
	require.NoError(t, err)
	var cases []answerCase
	require.NoError(t, json.Unmarshal(raw, &cases))
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			var forward AnswerTracker
			var back LastTurn
			for i := range c.Messages {
				forward.AddEntry(c.entry(t, i))
			}
			for i := range slices.Backward(c.Messages) {
				if !back.Back(c.entry(t, i)) {
					break
				}
			}
			for _, got := range [][]Answer{forward.Answers(), back.Answers()} {
				require.Len(t, got, len(c.Answers))
				for i, want := range c.Answers {
					assert.EqualValues(t, want.Index, got[i].Seq)
					assert.Equal(t, want.Supplement, got[i].Supplement)
					if want.Text != "" {
						assert.Equal(t, want.Text, got[i].Text)
					}
				}
			}
			// agent_end 里的消息没有条目 id，正文相同
			var live AnswerTracker
			for _, m := range c.Messages {
				live.AddMessage(m)
			}
			assert.Equal(t, AnswerTexts(forward.Answers()), AnswerTexts(live.Answers()))
		})
	}
}

// 结论再长也挤不掉后面的更正，更正再长也挤不掉结论。
func TestJoinTexts(t *testing.T) {
	long, short := strings.Repeat("长", 500), "更正：是 3 处"
	for _, texts := range [][]string{{long, short}, {short, long}, {long, short, long}, {long, long}} {
		got := JoinTexts(texts, 200)
		assert.LessOrEqual(t, utf8.RuneCountInString(got), 200)
		assert.Equal(t, len(texts), len(strings.Split(got, answerSep)))
		if slices.Contains(texts, short) {
			assert.Contains(t, got, short)
		}
	}
	assert.Equal(t, "a\n\nb", JoinTexts([]string{"a", "b"}, 4))
	assert.Equal(t, "abc", JoinTexts([]string{"abcdef"}, 3))
	assert.Equal(t, "cd", JoinTexts([]string{"ab", "cdef"}, 2), "一段都分不到时留最后的")
	assert.Empty(t, JoinTexts(nil, 10))
}
