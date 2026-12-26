package threads_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	tt "github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// 控制面重启后找一次投递（标签 a，正文 "[A] run"）所在回合的结局：只认它自己的结束记录，别的回合的正文与状态不带进来。
func TestRecoveredOutcomeTurns(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "data"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	o, err := tt.NewOrbs(st, "", filepath.Join(dir, "orbs"))
	require.NoError(t, err)
	t.Cleanup(o.Close)
	s := threads.New(threads.Config{DataDir: filepath.Join(dir, "data")}, st, o)
	t.Cleanup(s.Close)

	const a = "[A] run"
	busy := tt.Reply("A-PART", "toolUse", "")
	unknown := threads.TurnEvent{Status: threads.TurnUnknown, HasText: true}
	crashed := threads.TurnEvent{Status: threads.TurnError, Error: "agent_crashed", HasText: true}
	done := func(text string) threads.TurnEvent {
		return threads.TurnEvent{Status: threads.TurnCompleted, Text: text, HasText: true}
	}
	for name, tc := range map[string]struct {
		steps []tt.Step
		ok    bool
		want  threads.TurnEvent
	}{
		"消息还没出现":            {nil, false, unknown},
		"回合没结束":             {[]tt.Step{tt.User(a), busy}, false, unknown},
		"没有结束记录，后一回合成功":     {[]tt.Step{tt.User(a), busy, tt.User("b"), tt.Reply("B-TEXT", "stop", "")}, true, unknown},
		"没有结束记录，后一回合失败":     {[]tt.Step{tt.User(a), busy, tt.User("b"), tt.Reply("B-TEXT", "error", "B-ERR")}, true, unknown},
		"没有结束记录，后一回合还在跑":    {[]tt.Step{tt.User(a), tt.User("b"), tt.Reply("B-TEXT", "toolUse", "")}, true, unknown},
		"换过进程后的插话是新回合":      {[]tt.Step{tt.User(a), busy, tt.Custom("session_activation"), tt.Steer("b"), tt.Reply("B-TEXT", "stop", "")}, true, unknown},
		"退出之后的插话是新回合":       {[]tt.Step{tt.User(a), busy, tt.Custom("session_exit"), tt.Steer("b"), tt.Reply("B-TEXT", "stop", "")}, true, unknown},
		"回合中插话仍是同一回合":       {[]tt.Step{tt.User(a), busy, tt.Steer("hint"), tt.Reply("A-FINAL", "stop", ""), tt.User("b"), tt.Reply("B-TEXT", "stop", "")}, true, done("A-FINAL")},
		"结束之后的插话是新回合":       {[]tt.Step{tt.User(a), tt.Reply("A-FINAL", "stop", ""), tt.Steer("b"), tt.Reply("B-TEXT", "error", "B-ERR")}, true, done("A-FINAL")},
		"自动重试取最后一次":         {[]tt.Step{tt.User(a), tt.Reply("", "error", "overloaded"), tt.Reply("A-FINAL", "stop", "")}, true, done("A-FINAL")},
		"omp 重开会话时补记了中断":    {[]tt.Step{tt.User(a), busy, tt.Custom("session_exit"), tt.Reply("", "aborted", "exited"), tt.Custom("session_activation"), tt.User("b"), tt.Reply("B-TEXT", "stop", "")}, true, threads.TurnEvent{Status: threads.TurnAborted, Error: "exited", Text: "A-PART", HasText: true}},
		"崩溃后自动续跑完成":         {[]tt.Step{tt.User(a), busy, tt.Crash(), tt.Reply("", "aborted", "exited"), tt.Custom("session_activation"), tt.Resume(), tt.Reply("A-RESUMED", "stop", ""), tt.User("b"), tt.Reply("B-TEXT", "stop", "")}, true, done("A-RESUMED")},
		"没有结束记录，后一回合是技能且成功": {[]tt.Step{tt.User(a), busy, tt.Skill(false), tt.Reply("B-TEXT", "stop", "")}, true, unknown},
		"没有结束记录，后一回合是技能且失败": {[]tt.Step{tt.User(a), busy, tt.Skill(false), tt.Reply("B-TEXT", "error", "B-ERR")}, true, unknown},
		"结束之后的技能是新回合":       {[]tt.Step{tt.User(a), tt.Reply("A-FINAL", "stop", ""), tt.Skill(false), tt.Reply("B-TEXT", "error", "B-ERR")}, true, done("A-FINAL")},
		"回合中插进来的技能仍是同一回合":   {[]tt.Step{tt.User(a), busy, tt.Skill(true), tt.Reply("A-FINAL", "stop", "")}, true, done("A-FINAL")},
		"换过进程后插进来的技能是新回合":   {[]tt.Step{tt.User(a), busy, tt.Custom("session_activation"), tt.Skill(true), tt.Reply("B-TEXT", "stop", "")}, true, unknown},
		"续跑里的插话仍是同一回合":      {[]tt.Step{tt.User(a), tt.Crash(), tt.Resume(), busy, tt.Steer("hint"), tt.Reply("A-RESUMED", "stop", "")}, true, done("A-RESUMED")},
		"崩溃后由恢复提示接着做完":      {[]tt.Step{tt.User(a), busy, tt.Crash(), tt.User(threads.RecoveryHead + " Oryn restarted"), tt.Reply("A-RESUMED", "stop", "")}, true, done("A-RESUMED")},
		"崩溃后等续跑":            {[]tt.Step{tt.User(a), busy, tt.Crash(), tt.Reply("", "aborted", "exited"), tt.Custom("session_activation")}, false, crashed},
		"崩溃后没有续跑，主人开了新的回合":  {[]tt.Step{tt.User(a), busy, tt.Crash(), tt.User("b"), tt.Reply("B-TEXT", "stop", "")}, true, crashed},
		"没有崩溃提示的续跑文字是新回合":   {[]tt.Step{tt.User(a), busy, tt.Resume(), tt.Reply("B-TEXT", "stop", "")}, true, unknown},
	} {
		for _, legacy := range []bool{false, true} { // legacy：升级之前写出的，没有写出记录，按正文认
			id := ids.Thread()
			require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{ID: id, Kind: threads.KindWork, TitleSource: "auto", State: threads.StateIdle, SessionDir: "x", CreatedAt: 1, UpdatedAt: 1}))
			require.NoError(t, tt.Append(ctx, st, id, 50, tt.User("earlier"), tt.Reply("OLD", "stop", "")))
			if !legacy {
				require.NoError(t, tt.Written(ctx, st, id, "a", a))
			}
			require.NoError(t, tt.Append(ctx, st, id, 100, tc.steps...))
			got, ok, err := s.RecoveredOutcomeMatch(ctx, id, "a", func(text string) bool { return strings.HasPrefix(text, "[A]") }, 100)
			require.NoError(t, err)
			tc.want.ThreadID = id
			assert.Equal(t, tc.ok, ok, "%s legacy=%v", name, legacy)
			assert.Equal(t, tc.want, got, "%s legacy=%v", name, legacy)
		}
	}

	// 正文相同的几次投递：位置能唯一确定归属的才认，不按先后分
	same := func(steps ...any) func(tag string) (string, bool) { // string 是写出一次投递，tt.Step 是会话里的条目
		id := ids.Thread()
		require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{ID: id, Kind: threads.KindWork, TitleSource: "auto", State: threads.StateIdle, SessionDir: "x", CreatedAt: 1, UpdatedAt: 1}))
		for i, step := range steps {
			switch step := step.(type) {
			case string:
				require.NoError(t, tt.Written(ctx, st, id, step, a))
			case tt.Step:
				require.NoError(t, tt.Append(ctx, st, id, int64(100+i), step))
			}
		}
		return func(tag string) (string, bool) {
			ev, ok, err := s.RecoveredOutcomeMatch(ctx, id, tag, func(text string) bool { return text == a }, 0)
			require.NoError(t, err)
			return ev.Status + ":" + ev.Text, ok
		}
	}
	is := func(outcome func(string) (string, bool), tag, want string, wantOK bool) {
		t.Helper()
		got, ok := outcome(tag)
		assert.Equal(t, want, got, tag)
		assert.Equal(t, wantOK, ok, tag)
	}
	first, second := tt.Reply("FIRST", "stop", ""), tt.Reply("SECOND", "stop", "")
	got := same("a1", tt.User(a), first, "a2", tt.User(a), second)
	is(got, "a1", "completed:FIRST", true)
	is(got, "a2", "completed:SECOND", true)
	is(got, "before-upgrade", "unknown:", true)
	got = same("a1", tt.User(a), first, "a2")
	is(got, "a1", "completed:FIRST", true)
	is(got, "a2", "unknown:", false)
	got = same("a1", "a2", tt.User(a), second) // 其中一次没有执行，不知道是哪一次
	is(got, "a1", "unknown:", false)
	is(got, "a2", "unknown:", false)
}
