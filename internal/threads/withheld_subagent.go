package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 主人给子 agent 的插话（steer_subagent）进的是子 agent 自己的队列，Core 还没有查询与撤回它的命令（主会话的 get_queue 看不到）：
// 写出之后又打的码拦不住它。每条插话写出时登记在 subagent_steers，之后据此
//   - 在子 agent 的页面上显示发出了、还没读到的；
//   - 打码完成时告诉主人哪些子 agent 已经收到没遮的版本，并删掉 orb 里的副本。

// noteSteerLocked 登记一条正要写出的插话。登记不上就不发：之后打码时会漏掉它。调用方持有 t.mu。
func (s *Service) noteSteerLocked(ctx context.Context, t *thread, frame []byte, refs []string, images int, p *pendingCmd) error {
	if p == nil || p.steerKey != "" { // 没写出去、重新下发的已经登记过
		return nil
	}
	var h struct {
		SubagentID string `json:"subagentId"`
	}
	_ = json.Unmarshal(frame, &h)
	if refs == nil {
		refs = []string{}
	}
	list, _ := json.Marshal(refs)
	key := ids.New("ste")
	if err := s.st.Q.InsertSubagentSteer(ctx, db.InsertSubagentSteerParams{Key: key, ThreadID: t.id, SubagentID: h.SubagentID,
		Message: frameText(frame), Images: int64(images), Refs: string(list), CreatedAt: s.now()}); err != nil {
		return err
	}
	p.steerKey = key
	return nil
}

// dropSteer 删掉没被受理的插话的登记：子 agent 不会读到它。
func (s *Service) dropSteer(p *pendingCmd) {
	if p == nil || p.steerKey == "" {
		return
	}
	if err := s.st.Q.DeleteSubagentSteer(context.Background(), p.steerKey); err != nil {
		slog.Warn("threads: 删除没受理的插话登记失败", "err", err)
	}
}

// revokeSteered 删掉随插话投递到 orb、之后又打了码的附件副本。orb 不可用时留到下次。
func (s *Service) revokeSteered(ctx context.Context, t *thread) {
	rows, err := s.st.Q.ListUnrevokedSubagentSteers(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取给子 agent 的插话失败", "thread", t.id, "err", err)
		return
	}
	for _, r := range rows {
		held, err := s.st.Q.ListWithheldAmong(ctx, steerRefs(r))
		if err != nil || len(held) == 0 {
			continue
		}
		t.mu.Lock()
		ready := s.orbState(t.orbID) == orbStateReady
		if ready {
			s.revokeDelivered(t.id, t.orbID, held)
		}
		t.mu.Unlock()
		if !ready {
			return
		}
		if err := s.st.Q.MarkSubagentSteerRevoked(ctx, r.Key); err != nil {
			slog.Warn("threads: 记录插话的副本已删除失败", "thread", t.id, "err", err)
		}
	}
}

func steerRefs(r db.SubagentSteer) (refs []string) {
	_ = json.Unmarshal([]byte(r.Refs), &refs)
	return refs
}

// tellSteered 在副本 child 的打码登记之后，找出已经收到没遮版本的子 agent：返回本线程的，别的线程（fork 的另一边）里的在那边提醒。
func (s *Service) tellSteered(ctx context.Context, threadID, child string) ([]string, error) {
	rows, err := s.st.Q.ListSubagentsSentMarked(ctx, []string{copyMark + child, unsureMark + copyMark + child})
	if err != nil {
		return nil, err
	}
	others := map[string][]string{}
	var here []string
	for _, r := range rows {
		others[r.ThreadID] = append(others[r.ThreadID], r.SubagentID)
		if r.ThreadID == threadID {
			here = append(here, r.SubagentID)
		}
	}
	for id, subs := range others {
		format := "刚打码的图片，没有遮住的版本之前已随插话发给子 agent：%s。发给子 agent 的收不回来。"
		if s.ownerLanguage(ctx) == apigen.En {
			format = "An unredacted version of the image you just redacted was already sent to subagent %s. Messages sent to subagents can't be taken back."
		}
		s.warnOwner(id, fmt.Sprintf(format, strings.Join(subs, ", ")))
	}
	return here, nil
}

// SubagentSteers 列出主人给一个子 agent 发过的插话。
func (s *Service) SubagentSteers(ctx context.Context, threadID, subagentID string) ([]apigen.SubagentSteer, error) {
	if _, err := s.get(ctx, threadID); err != nil {
		return nil, err
	}
	rows, err := s.st.Q.ListSubagentSteers(ctx, db.ListSubagentSteersParams{ThreadID: threadID, SubagentID: subagentID})
	if err != nil {
		return nil, err
	}
	out := make([]apigen.SubagentSteer, len(rows))
	for i, r := range rows {
		held, err := s.st.Q.ListWithheldAmong(ctx, steerRefs(r))
		if err != nil {
			return nil, err
		}
		out[i] = apigen.SubagentSteer{Key: r.Key, Message: r.Message, Images: int(r.Images), CreatedAt: r.CreatedAt, Redacted: len(held) > 0}
	}
	return out, nil
}
