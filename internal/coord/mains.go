package coord

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M44：每个 Bot 一条主线。主线的内存状态（主线 id、分段计数与静止定时器、受限的一段、承诺追问、收件的合并定时器与
// 在途投递）按 Bot 分片，一个 Bot 的受限投递或收件不会挡住别的 Bot。

// botMain 是一个 Bot 的主线与收件的内存状态。mainID、ep、restrict、promiseKey 与 inbox 的 stop / retry 由 s.mu 保护；
// inbox.sending 由 sendMu 保护（sendMu 串行化这个 Bot 的收件投递）；ensureMu 让 EnsureMain 按 Bot 单飞。
type botMain struct {
	botID      string
	mainID     string
	ep         mainEpisode
	restrict   mainRestrict
	promiseKey string
	inbox      inboxState
	// proactive 是已投出、回合还没结束的不受限主动收件投递（M55，键 = 标签去掉前缀；s.mu 保护）。
	proactive map[string]*proactiveSend
	sendMu    sync.Mutex
	ensureMu  sync.Mutex
	// ownerHandoffs 是正在交给发送队列的提问结果和事项通知数（sendMu 保护），交接期间不能开始受限切换。
	ownerHandoffs int
}

// proactiveSend 是一笔不受限的主动收件投递（M55）：投递关口据此把这一回合说的话算作主动。
type proactiveSend struct {
	since   time.Time
	kind    string
	sources []string
}

// botMain 返回 Bot 的主线状态（没有则建一份）。botID 为空 = 主 Bot。调用方不持 s.mu。
func (s *Service) botMain(botID string) *botMain {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.botMainLocked(botID)
}

// botMainLocked 同 botMain，调用方持 s.mu。
func (s *Service) botMainLocked(botID string) *botMain {
	if botID == "" {
		botID = bots.PrimaryID
	}
	bm := s.mains[botID]
	if bm == nil {
		if s.mains == nil {
			s.mains = map[string]*botMain{}
		}
		bm = &botMain{botID: botID}
		s.mains[botID] = bm
	}
	return bm
}

// mainOfLocked 返回主线 threadID 所属 Bot 的状态；不是已知的主线时为 nil。调用方持 s.mu。
func (s *Service) mainOfLocked(threadID string) *botMain {
	if threadID == "" {
		return nil
	}
	botID, ok := s.mainBots[threadID]
	if !ok {
		return nil
	}
	return s.mains[botID]
}

// isMainID 报告 threadID 是否是某个 Bot 的主线（只查内存，Observer 回调用）。
func (s *Service) isMainID(threadID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.mainBots[threadID]
	return ok
}

// setMainID 记下 Bot 的主线 id（Observer 回调据此识别主线，不读库）。
func (s *Service) setMainID(botID, threadID string) {
	if botID == "" {
		botID = bots.PrimaryID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	bm := s.botMainLocked(botID)
	if bm.mainID == threadID {
		return
	}
	if bm.mainID != "" {
		delete(s.mainBots, bm.mainID)
	}
	bm.mainID = threadID
	if s.mainBots == nil {
		s.mainBots = map[string]string{}
	}
	s.mainBots[threadID] = botID
}

// mainIDOf 返回 Bot 已知的主线 id（空 = 本进程还不知道）。
func (s *Service) mainIDOf(botID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.botMainLocked(botID).mainID
}

// loadMainIDs 在启动时读出全部主线 id。没有 bot_id 的主线（0106 之前、且当时没有主 Bot）按主 Bot。
func (s *Service) loadMainIDs(ctx context.Context) {
	rows, err := s.st.Q.ListMainThreads(ctx)
	if err != nil {
		slog.Warn("coord: 读取主线失败", "err", err)
		return
	}
	for _, r := range rows {
		s.setMainID(derefStr(r.BotID), r.ID)
	}
}

// inboxBot 返回收件行投给的 Bot（NULL = 主 Bot）。
func inboxBot(r db.AssistantInbox) string {
	if r.BotID == nil || *r.BotID == "" {
		return bots.PrimaryID
	}
	return *r.BotID
}

// threadBot 返回对话所属的 Bot：助手对话与主线取 threads.bot_id，没有 bot_id 的（旧行、Space 协调者）按主 Bot。
func (s *Service) threadBot(ctx context.Context, threadID string) (db.Bot, error) {
	id, err := s.st.Q.GetThreadBotID(ctx, threadID)
	if err != nil {
		return db.Bot{}, err
	}
	if id == nil {
		return s.st.Q.GetPrimaryBot(ctx)
	}
	return s.st.Q.GetBot(ctx, *id)
}

// threadBotID 同 threadBot，只要 id；读取失败按主 Bot（调用方据此取状态或写 bot_id，宁可落到主 Bot 也不丢）。
func (s *Service) threadBotID(ctx context.Context, threadID string) string {
	id, err := s.st.Q.GetThreadBotID(ctx, threadID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("coord: 读取对话所属 Bot 失败", "thread", threadID, "err", err)
	}
	if err != nil || id == nil || *id == "" {
		return bots.PrimaryID
	}
	return *id
}

// knownBots 返回内存里有状态的 Bot（flushInbox 复位它们的受限状态用）。
func (s *Service) knownBots() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.mains))
	for id := range s.mains {
		out = append(out, id)
	}
	return out
}

// OnBotArchived 接 bots.Config.OnArchived（M44）。归档：把这个 Bot 在途的确认卡与守门人卡（含排队的）按过期处理，归档
// 它的主线，暂停它的定时与主线上的提醒，park 它在共享电脑上的屏（M45），并让它离开所在的房间（M46：成员标 bot_archived、
// 写系统行；已在跑的房间回合照常结束，之后不再派发）。取消归档反过来：先恢复主线，再恢复因归档暂停的定时与因归档离开的
// 房间（屏按需再起）。它的手动对话不动。
func (s *Service) OnBotArchived(ctx context.Context, botID string, archived bool) {
	mainID := ""
	switch row, err := s.st.Q.GetMainThreadByBot(ctx, botID); {
	case err == nil:
		mainID = row.ID
	case !errors.Is(err, sql.ErrNoRows):
		slog.Warn("coord: 读取 Bot 的主线失败", "bot", botID, "err", err)
	}
	if archived {
		s.expireBotCards(ctx, botID)
		if mainID != "" {
			if _, err := s.th.SetMainArchived(ctx, mainID, true); err != nil {
				slog.Warn("coord: 归档 Bot 的主线失败", "bot", botID, "thread", mainID, "err", err)
			}
		}
		if s.sched != nil {
			if err := s.sched.BotArchived(ctx, botID, mainID); err != nil {
				slog.Warn("coord: 暂停 Bot 的定时失败", "bot", botID, "err", err)
			}
		}
		s.parkBotScreen(ctx, botID)
		if r := s.roomArchiver(); r != nil {
			if err := r.BotArchived(ctx, botID); err != nil {
				slog.Warn("coord: Bot 离开房间失败", "bot", botID, "err", err)
			}
		}
		return
	}
	if mainID != "" {
		if _, err := s.th.SetMainArchived(ctx, mainID, false); err != nil {
			slog.Warn("coord: 恢复 Bot 的主线失败", "bot", botID, "thread", mainID, "err", err)
		}
	}
	if s.sched != nil {
		if err := s.sched.BotUnarchived(ctx, botID, mainID); err != nil {
			slog.Warn("coord: 恢复 Bot 的定时失败", "bot", botID, "err", err)
		}
	}
	// 主线恢复之后再回到房间：成员变化刷新提示词时主线已可用
	if r := s.roomArchiver(); r != nil {
		if err := r.BotUnarchived(ctx, botID); err != nil {
			slog.Warn("coord: Bot 回到房间失败", "bot", botID, "err", err)
		}
	}
}

// roomBotArchiver 是 Bot 归档级联到房间所需的能力（*rooms.Service 实现）。
type roomBotArchiver interface {
	BotArchived(ctx context.Context, botID string) error
	BotUnarchived(ctx context.Context, botID string) error
}

// roomArchiver 返回房间服务的归档级联能力；未设置房间服务（或它不支持）时为 nil。
func (s *Service) roomArchiver() roomBotArchiver {
	r, _ := s.room.svc.(roomBotArchiver)
	return r
}

// expireBotCards 让 Bot 在途的卡按过期处理：先把排队的守门人记录置 refused（免得过期亮卡时点亮下一张），再让它对话里
// 待答的确认卡与守门人卡过期（撤回卡片、告知对话）。
func (s *Service) expireBotCards(ctx context.Context, botID string) {
	k := &s.keeper
	k.queueMu.Lock()
	for {
		rv, err := s.st.Q.NextQueuedGateReview(ctx, botID)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				slog.Warn("coord: 读取守门人队列失败", "bot", botID, "err", err)
			}
			break
		}
		s.refuseQueued(ctx, rv, "the bot was archived.")
	}
	k.queueMu.Unlock()
	rows, err := s.st.Q.ListPendingAssistantConfirmations(ctx)
	if err != nil {
		slog.Warn("coord: 读取待答确认卡失败", "err", err)
		return
	}
	for _, row := range rows {
		if s.threadBotID(ctx, row.ThreadID) == botID {
			s.expireConfirmation(ctx, row)
		}
	}
}
