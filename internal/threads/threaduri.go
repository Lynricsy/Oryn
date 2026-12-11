package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 线程提及（见 docs/protocol.md「线程提及」）：主人在输入框里用 @ 提及另一条线程，消息正文里写作 thread://<线程 id>。
// - 读：agent 启动时控制面用 set_host_uri_schemes 把 thread:// 登记成 Core 的宿主 URI，模型 `read thread://<id>` 时 Core 发
//   host_uri_request，控制面按调用方线程原有的读取范围（工作线程：亲属与同项目 / 同 Space；协调对话：read_thread 的范围）
//   取那条线程的对话记录写回 host_uri_result。`thread://` 不带 id 列出可读的线程。
// - 写：主人亲发的消息里出现的 thread://<id> 记入 thread_mentions；orb 内的 `oryn thread send / show / wait` 因此也能联系
//   被提及的线程（仍须在读取范围内）。协调对话本来就有 send_message。

// threadURIScheme 是线程提及的宿主 URI scheme。
const threadURIScheme = "thread"

// threadURITimeout 是一次 thread:// 读取的上限。
const threadURITimeout = 20 * time.Second

// threadURIPrefix 是 hostCalls 里 thread:// 读取的键前缀（与宿主工具调用共用取消表，但 id 空间分开）。
const threadURIPrefix = "uri:"

// threadMentionRE 是消息正文里的线程提及（与 ids.Thread 的格式一致）。
var threadMentionRE = regexp.MustCompile(`thread://(T-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)

// ThreadMentions 返回 text 里提到的线程 id（去重，按出现顺序）。
func ThreadMentions(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range threadMentionRE.FindAllStringSubmatch(text, -1) {
		if id := m[1]; !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// hostURISchemesFrame 是登记 thread:// 的 set_host_uri_schemes 初始化帧。
func hostURISchemesFrame() apigen.OmpFrame {
	return apigen.OmpFrame{"type": "set_host_uri_schemes", "schemes": []apigen.OmpFrame{{
		"scheme": threadURIScheme,
		"description": "Oryn threads, read-only. thread://<id> is the conversation of a thread the owner mentioned " +
			"(add ?tail=N, ?beforeSeq=S or ?aroundSeq=S to page); thread:// lists the threads this one can read.",
	}}}
}

// ThreadURIRequest 是一次 thread:// 读取：调用方线程（种类、所属 Space）与 Core 给的完整 URL。
type ThreadURIRequest struct {
	ThreadID, Kind, SpaceID, URL string
}

// ThreadURIResult 是 thread:// 读取的结果：Content 是给模型的文本；IsError 时 Content 是错误说明。
type ThreadURIResult struct {
	Content string
	IsError bool
}

// recordThreadMentions 把主人亲发的带正文命令（chatSecretFields）里提到的线程记入 thread_mentions。不提线程的帧不读库；
// 写库失败只记日志，不挡消息。
func (s *Service) recordThreadMentions(ctx context.Context, threadID, cmdType string, frame []byte) {
	field, ok := chatSecretFields[cmdType]
	if !ok || !bytes.Contains(frame, []byte(threadURIScheme+"://")) {
		return
	}
	var m map[string]json.RawMessage
	var text string
	if json.Unmarshal(frame, &m) != nil || json.Unmarshal(m[field], &text) != nil {
		return
	}
	now := s.now()
	for _, id := range ThreadMentions(text) {
		if id == threadID {
			continue
		}
		if err := s.st.Q.AddThreadMention(ctx, db.AddThreadMentionParams{ThreadID: threadID, TargetID: id, CreatedAt: now}); err != nil {
			slog.Warn("threads: 记录线程提及失败", "thread", threadID, "target", id, "err", err)
		}
	}
}

// hostURIRequestFrame 是 Core 的 host_uri_request 帧。
type hostURIRequestFrame struct {
	ID        string `json:"id"`
	Operation string `json:"operation"`
	URL       string `json:"url"`
}

// hostURIRequestLocked 在后台解析一次 thread:// 读取并把结果写回 agent 流。调用方持有 t.mu。
func (s *Service) hostURIRequestLocked(t *thread, line []byte) {
	var f hostURIRequestFrame
	if json.Unmarshal(line, &f) != nil || f.ID == "" {
		return
	}
	key := threadURIPrefix + f.ID
	if _, dup := t.hostCalls[key]; dup {
		// orbd 在新流上重放的同一请求：已在执行
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, threadURITimeout)
	t.hostCalls[key] = cancel
	req := ThreadURIRequest{ThreadID: t.id, Kind: t.kind, SpaceID: t.spaceID, URL: f.URL}
	coord := s.coord
	s.go_(func(context.Context) {
		defer cancel()
		var res ThreadURIResult
		switch {
		case f.Operation != "read":
			res = ThreadURIResult{Content: "thread:// is read-only", IsError: true}
		case coord == nil:
			res = ThreadURIResult{Content: "thread:// is not available: the coordinator is not configured", IsError: true}
		default:
			res = coord.ReadThreadURI(ctx, req)
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if _, live := t.hostCalls[key]; !live {
			// Core 已取消（host_uri_cancel）或 agent 已退出：结果作废
			return
		}
		delete(t.hostCalls, key)
		if t.agent == nil {
			return
		}
		out := map[string]any{"type": "host_uri_result", "id": f.ID, "content": res.Content, "contentType": "text/plain"}
		if res.IsError {
			out["isError"] = true
		}
		frame, err := json.Marshal(out)
		if err != nil || !t.agent.send(frame) {
			slog.Warn("threads: thread:// 结果未能写入 agent 流", "thread", t.id, "err", err)
		}
	})
}

// cancelHostURILocked 处理 host_uri_cancel{targetId}。调用方持有 t.mu。
func cancelHostURILocked(t *thread, line []byte) {
	var f struct {
		TargetID string `json:"targetId"`
	}
	if json.Unmarshal(line, &f) != nil {
		return
	}
	key := threadURIPrefix + f.TargetID
	if cancel, ok := t.hostCalls[key]; ok {
		delete(t.hostCalls, key)
		cancel()
	}
}
