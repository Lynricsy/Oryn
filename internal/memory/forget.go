package memory

import (
	"context"
	"net/http"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 忘掉的线程不再写入记忆。Core 每次发来的都是整段会话，忘掉之后再聊一句就会把旧对话整个写回来，所以记下「这个线程不再记」：
// 网关拒收它的写入，新启动的 agent 不再自动写入，召回不受影响。标记记在 owner_memory_exclusions：线程的排除项让它不进助手记忆，
// 另加一条 forgotten:<线程> 让它也不进工程记忆；主人只设「不进助手记忆」时没有后一条。
// 副本带着同一段对话，也各有自己的标记：已有的在忘掉时一起记，之后复制的在建副本的事务里抄（threads.insertThread）。写入时只查
// 线程自己，来源线程删掉之后仍然有效。

// forgottenMark 是后一条标记的前缀。
const forgottenMark = "forgotten:"

// errThreadForgotten 是网关对忘掉的线程的应答。422 让 Core 把主动记的内容移进隔离区、不再重发。
var errThreadForgotten = &Error{Status: http.StatusUnprocessableEntity, Code: "memory_thread_forgotten", Message: "这个线程已从记忆里忘掉，不再写入"}

// ExcludeThread 让线程与它现有的全部副本不再进助手记忆，返回这次新记的标记。
func (s *Service) ExcludeThread(ctx context.Context, threadID string) ([]string, error) {
	return s.markThread(ctx, threadID, "")
}

// forgetThread 让线程与它现有的全部副本不再进工程记忆与助手记忆，返回这次新记的标记。
func (s *Service) forgetThread(ctx context.Context, threadID string) ([]string, error) {
	added, err := s.markThread(ctx, threadID, forgottenMark)
	if err != nil {
		return added, err
	}
	more, err := s.markThread(ctx, threadID, "")
	return append(added, more...), err
}

// markThread 给线程与它的副本补上 mark。边记边可能有新的副本，所以一直查到没有漏的为止。
func (s *Service) markThread(ctx context.Context, threadID, mark string) ([]string, error) {
	ctx = context.WithoutCancel(ctx)
	var added []string
	for {
		ids, err := s.cfg.Q.ListUnmarkedForks(ctx, db.ListUnmarkedForksParams{ThreadID: threadID, Mark: mark})
		if err != nil || len(ids) == 0 {
			return added, err
		}
		for _, id := range ids {
			if err := s.cfg.Q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{
				Kind: string(apigen.OwnerMemoryExclusionThread), TargetID: mark + id, CreatedAt: s.cfg.Now().UnixMilli(),
			}); err != nil {
				return added, err
			}
			added = append(added, mark+id)
		}
	}
}

// unmark 撤掉 marks。
func (s *Service) unmark(ctx context.Context, marks []string) error {
	for _, id := range marks {
		if _, err := s.cfg.Q.DeleteOwnerMemoryExclusion(context.WithoutCancel(ctx), db.DeleteOwnerMemoryExclusionParams{
			Kind: string(apigen.OwnerMemoryExclusionThread), TargetID: id,
		}); err != nil {
			return err
		}
	}
	return nil
}

// isConversation 报告 document 是不是线程的会话本身：Core 用会话 id 命名它，agent 主动记的单条另有前缀。
func isConversation(row db.MemoryDocument) bool {
	return row.ThreadID != nil && !strings.HasPrefix(row.DocumentID, "omp-retain-") && !strings.HasPrefix(row.DocumentID, "oryn-")
}
