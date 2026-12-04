package coord

import (
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 承诺核查（M36 S6，D2 只做主线）：主线一回合结束时，最后一条回复承诺了「稍后告诉你」，却没有任何东西会叫醒它——
// 没有线程回报到主线、没有线程内定时（提醒）、本回合链也没有派线程 / 发消息 / 设定时——就追问一次。同一条触发消息
// （主人消息或自动来料）引起的回合链至多追问一次；由追问、恢复提示或看门狗开启的回合不核查，也不计入主线一段的回合数。

// selfCheckText 是追问的正文。
const selfCheckText = "[Oryn self-check · automatic] Your last message promised a later update, but nothing will wake you up: " +
	"no thread is reporting back to this conversation and no reminder is set. Either finish now and give the answer, set a reminder " +
	"or dispatch a thread that will report back, or tell the owner plainly what you are waiting for. If you already answered, do nothing."

// 系统通知的首行开头：以它们开头的消息开启的回合不核查。
var systemNoticeHeads = []string{"[Oryn self-check · automatic]", "[Oryn recovery · automatic]", "[Oryn watchdog · automatic]"}

// promiseCheckDelay 是主线回到 idle 之后等转录入库的时间（变量：测试可调）。
var promiseCheckDelay = 3 * time.Second

// promiseOpeners 是本回合链里会让结果自己回来的宿主工具。
var promiseOpeners = []string{ToolCreateThread, ToolSendMessage, ToolSetSchedule}

var (
	// promiseRes 认出「稍后再告诉你」类的承诺。中文按「时间 / 条件 + 告知动作 + 对象」与「我先查一下」结尾；英文按固定短语。
	promiseRes = []*regexp.Regexp{
		regexp.MustCompile(`(稍后|待会儿?|等会儿?|一会儿?|回头|晚点|晚些|之后|随后|完成后|做完后|好了后|结束后|有结果后?|出结果后?|查到后?|确认后)[^。！？\n]{0,20}(告诉|通知|汇报给?|反馈给?|同步给?|回复|答复|跟)(你|您|主人)`),
		regexp.MustCompile(`(稍后|待会儿?|等会儿?|回头|晚点|晚些|随后)(再)?(汇报|回复|答复|同步进展|更新进展|给出结果|给你答复)`),
		regexp.MustCompile(`(我|让我)(先|去|再)(查|看|确认|研究|检查|核实|问)(一下|一查|看)[^。！？\n]{0,10}[。！…~～]*\s*$`),
		regexp.MustCompile(`(?i)\b(i'?ll|i will|let me)\b[^.!?\n]{0,40}\b(get back to you|report back|circle back|follow up with you|update you|let you know|keep you posted)\b`),
		regexp.MustCompile(`(?i)\b(will|going to)\b[^.!?\n]{0,20}\b(get back to you|report back|circle back|let you know (when|once|after))\b`),
		regexp.MustCompile(`(?i)\blet me (check|look into|look at|find out)\b[^.!?\n]{0,30}[.!…]*\s*$`),
	}
	// promiseExcludes 是把球交给主人的说法：先从文本里去掉，再认承诺。
	promiseExcludes = regexp.MustCompile(`(?i)(有(任何)?(需要|问题|疑问)[^。！？\n]{0,10}(再)?(告诉|通知|联系)我|随时(告诉|通知)我|let me know|tell me (if|when|whether)|ping me)`)
)

// promisesLater 报告回复是否承诺了稍后再汇报。
func promisesLater(text string) bool {
	text = promiseExcludes.ReplaceAllString(text, "")
	for _, re := range promiseRes {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// schedulePromiseCheck 在主线 working→idle（持 s.mu）时排一次承诺核查。用自己的定时器，不经 cfg.AfterFunc：那是主线
// 静止定时器的注入点，测试按它的顺序触发。
func (s *Service) schedulePromiseCheck(mainID string) {
	time.AfterFunc(promiseCheckDelay, func() { s.checkPromise(context.Background(), mainID) })
}

// checkPromise 核查主线最后一回合的承诺，需要时追问一次。
func (s *Service) checkPromise(ctx context.Context, mainID string) {
	t, err := s.st.Q.GetThread(ctx, mainID)
	if err != nil || t.State != threads.StateIdle || t.ArchivedAt != nil {
		return // 又开始了新回合（它结束时再核查），或主线不在
	}
	branch, err := s.activeBranch(ctx, t)
	if err != nil {
		slog.Warn("coord: 承诺核查读取主线失败", "thread", mainID, "err", err)
		return
	}
	key, since, reply := lastTurnChain(branch)
	if key == "" || reply == "" || !promisesLater(reply) {
		return
	}
	s.mu.Lock()
	done := s.promiseKey == key
	s.mu.Unlock()
	if done || s.willWake(ctx, mainID, since) {
		return
	}
	s.mu.Lock()
	if s.promiseKey == key {
		s.mu.Unlock()
		return
	}
	s.promiseKey = key
	s.mu.Unlock()
	s.markMainAutoTurn(mainID)
	if _, err := s.autoDeliverFn(ctx, mainID, threads.AutoMessage{Text: selfCheckText, Tag: ids.New("chk")}, nil); err != nil {
		slog.Warn("coord: 投递承诺追问失败", "thread", mainID, "err", err)
		s.clearMainAutoTurn()
	}
}

// lastTurnChain 从活动分支取最后一个回合链：key 是开启它的那条 user 消息的条目 id，since 是它的时间，reply 是其后最后一条
// 有文本的 assistant 回复。链由系统通知（追问、恢复、看门狗）开启时 key 为空：不核查。
func lastTurnChain(branch []transcript.Entry) (key string, since int64, reply string) {
	for i := len(branch) - 1; i >= 0; i-- {
		m, ok := transcript.ParseMessage(branch[i])
		if !ok {
			continue
		}
		switch m.Role {
		case "assistant":
			if reply == "" && strings.TrimSpace(m.Text) != "" {
				reply = m.Text
			}
		case "user":
			for _, h := range systemNoticeHeads {
				if strings.HasPrefix(m.Text, h) {
					return "", 0, ""
				}
			}
			if branch[i].TS != nil {
				since = *branch[i].TS
			}
			return branch[i].EntryID, since, reply
		}
	}
	return "", 0, ""
}

// willWake 报告是否有东西会把结果带回主线：有回报登记指向它、它上面有启用的线程内定时，或本回合链（since 之后）派过线程、
// 发过消息、设过定时。读库失败时按「会」处理（宁可不追问）。
func (s *Service) willWake(ctx context.Context, mainID string, since int64) bool {
	reps, err := s.st.Q.ListThreadReportsTo(ctx, mainID)
	if err != nil || len(reps) > 0 {
		return true
	}
	n, err := s.st.Q.CountEnabledThreadSchedules(ctx, &mainID)
	if err != nil || n > 0 {
		return true
	}
	names, err := s.st.Q.ListHostToolIntentNamesSince(ctx, db.ListHostToolIntentNamesSinceParams{ThreadID: mainID, Since: since})
	if err != nil {
		return true
	}
	return slices.ContainsFunc(names, func(n string) bool { return slices.Contains(promiseOpeners, n) })
}

// markMainAutoTurn 记下即将投给主线的是系统通知：它开启的回合结束时不计入一段的回合数、不做承诺核查。
func (s *Service) markMainAutoTurn(threadID string) {
	s.mu.Lock()
	if threadID == s.mainID {
		s.mainEp.autoTurn = true
	}
	s.mu.Unlock()
}

func (s *Service) clearMainAutoTurn() {
	s.mu.Lock()
	s.mainEp.autoTurn = false
	s.mu.Unlock()
}
