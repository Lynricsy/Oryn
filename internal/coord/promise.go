package coord

import (
	"context"
	"regexp"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 承诺核查（M40 S6，D2 只做主线）：主线一回合结束时，说出口的最后一条消息（M41 起是 tell_owner 或送达兜底，见 tell.go）
// 承诺了「稍后告诉你」，却没有任何东西会叫醒它——没有线程回报到主线、没有线程内定时（提醒）、本回合链也没有派线程 /
// 发消息 / 设定时——就追问一次。同一条触发消息（主人消息或自动来料）引起的回合链至多追问一次；由追问、恢复提示或看门狗
// 开启的回合不核查，也不计入主线一段的回合数。

// selfCheckText 是追问的正文。
const selfCheckText = "[Oryn self-check · automatic] Your last message promised a later update, but nothing will wake you up: " +
	"no thread is reporting back to this conversation and no reminder is set. Either finish now and give the answer, set a reminder " +
	"or dispatch a thread that will report back, or tell the owner plainly what you are waiting for. If you already answered, do nothing."

// 系统通知的首行开头：以它们开头的消息开启的回合不核查。
var systemNoticeHeads = []string{"[Oryn self-check · automatic]", "[Oryn recovery · automatic]", "[Oryn watchdog · automatic]", gateStopHeader}

// promiseCheckDelay 是主线回到 idle 之后等转录入库、再做回合核查的时间（变量：测试可调）。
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

// scheduleTurnCheck 在主线回合结束（working→idle 或 working→只剩确认卡的 awaiting_input，持 s.mu）时排一次回合核查（tell.go checkMainTurn），
// 之后为刚结束的回合生成标题（turntitle.go，后台）。用自己的定时器，不经 cfg.AfterFunc：那是主线静止定时器的注入点，测试按它的顺序触发。
func (s *Service) scheduleTurnCheck(mainID string) {
	time.AfterFunc(promiseCheckDelay, func() {
		s.checkMainTurn(context.Background(), mainID)
		s.requestTurnTitles(mainID, false)
	})
}

// willWake 报告是否有东西会把结果带回主线：有回报登记指向它、它上面有启用的线程内定时，或本回合链（since 之后）派过线程、
// 发过消息、设过定时、挂着提问卡。读库失败时按「会」处理（宁可不追问）。
func (s *Service) willWake(ctx context.Context, mainID string, since int64) bool {
	reps, err := s.st.Q.ListThreadReportsTo(ctx, mainID)
	if err != nil || slices.ContainsFunc(reps, func(r db.ThreadReport) bool { return r.Phase != phaseNoted && r.Phase != phaseLate }) {
		return true
	}
	n, err := s.st.Q.CountEnabledThreadSchedules(ctx, &mainID)
	if err != nil || n > 0 {
		return true
	}
	if n, err = s.st.Q.CountPendingOwnerQuestions(ctx, mainID); err != nil || n > 0 {
		return true
	}
	names, err := s.st.Q.ListHostToolIntentNamesSince(ctx, db.ListHostToolIntentNamesSinceParams{ThreadID: mainID, Since: since})
	if err != nil {
		return true
	}
	return slices.ContainsFunc(names, func(n string) bool { return slices.Contains(promiseOpeners, n) })
}

// markMainAutoTurn 记下即将投给主线 threadID 的是系统通知：它开启的回合结束时不计入一段的回合数、不做承诺核查。
// 可以叠加（每次投递一个）。不是主线时什么也不做。
func (s *Service) markMainAutoTurn(threadID string) {
	s.addMainAutoTurn(threadID, 1)
}

// clearMainAutoTurn 撤回一次 markMainAutoTurn（系统通知没投出去）。
func (s *Service) clearMainAutoTurn(threadID string) {
	s.addMainAutoTurn(threadID, -1)
}

func (s *Service) addMainAutoTurn(threadID string, d int) {
	s.mu.Lock()
	if bm := s.mainOfLocked(threadID); bm != nil {
		bm.ep.autoTurns = max(0, bm.ep.autoTurns+d)
	}
	s.mu.Unlock()
}
