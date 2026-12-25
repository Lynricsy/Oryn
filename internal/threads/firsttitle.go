package threads

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 标题由 omp 在第一条消息之后生成，要等几秒，也可能一直没有。这之前先用第一条消息的开头顶上，免得列表里全是「未命名线程」。
// 顶替的标题写进 title、title_source 仍为 auto：omp 的标题到了照常取代它，主人改名也不受影响。

// standInRunes 是顶替标题的长度上限。
const standInRunes = 30

// textStandIn 取正文第一个非空行的开头；没有正文时为空。
func textStandIn(text string) string {
	for line := range strings.Lines(text) {
		// 自动消息的来源头行不是内容
		if line = cleanTitle(line); line == "" || strings.HasPrefix(line, "[Oryn ") {
			continue
		}
		if utf8.RuneCountInString(line) > standInRunes {
			return strings.TrimSpace(truncText(line, standInRunes)) + "…"
		}
		return line
	}
	return ""
}

// firstMessage 返回线程里第一条用户消息的正文；还没有时为空。
func firstMessage(ctx context.Context, q *db.Queries, threadID string) string {
	raw, err := q.FirstUserMessage(ctx, threadID)
	if err != nil {
		return ""
	}
	var e struct {
		Message json.RawMessage `json:"message"`
	}
	_ = json.Unmarshal([]byte(raw), &e)
	_, text := messageText(e.Message)
	return text
}

// PublicTitle 是公开分享里用的标题：顶替的标题就是第一条消息的原文，不放进链接预览与卡片，按没有标题处理。
func PublicTitle(ctx context.Context, q *db.Queries, th db.Thread) string {
	if th.Title != "" && th.TitleSource == string(apigen.ThreadTitleSourceAuto) && th.Title == textStandIn(firstMessage(ctx, q, th.ID)) {
		return ""
	}
	return th.Title
}

// standInTitle 从一条消息取顶替标题：正文开头；没有正文时用附件名或「图片」。都没有时为空。
func (s *Service) standInTitle(ctx context.Context, text string, images int, attachments []string) string {
	if title := textStandIn(text); title != "" {
		return title
	}
	if len(attachments) > 0 {
		if a, err := s.st.Q.GetAttachment(ctx, attachments[0]); err == nil && !strings.HasPrefix(a.Mime, "image/") {
			return cleanTitle(a.Name)
		}
		images = len(attachments)
	}
	switch {
	case images == 0:
		return ""
	case s.ownerLanguage(ctx) == apigen.En:
		return "Image"
	}
	return "图片"
}

// TitlePending 报告线程的标题是不是顶替的、omp 的标题还没到（完成通知会为它多等一会儿）。
func (s *Service) TitlePending(threadID string) bool {
	s.mu.Lock()
	t := s.threads[threadID]
	s.mu.Unlock()
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.titlePending
}

// ownerMessaged 在受理主人的一条消息之后调用：已归档的线程移出归档（自动消息不算，它们本来就不收），还没有标题的先顶上一个。
func (s *Service) ownerMessaged(ctx context.Context, t *thread, frame []byte, attachments []string) {
	row, err := s.st.Q.GetThread(ctx, t.id)
	if err != nil {
		return
	}
	if row.ArchivedAt != nil && !t.main {
		no := false
		if _, err := s.Patch(ctx, t.id, apigen.ThreadPatch{Archived: &no}); err != nil {
			slog.Warn("threads: 主人继续对话，但没能移出归档", "thread", t.id, "err", err)
		}
	}
	if row.Title != "" || t.main {
		return
	}
	var m struct {
		Message string            `json:"message"`
		Images  []json.RawMessage `json:"images"`
	}
	_ = json.Unmarshal(frame, &m)
	// 以前就没有标题的线程取它的第一条消息，不取这一条：PublicTitle 按第一条认
	if first := firstMessage(ctx, s.st.Q, t.id); textStandIn(first) != "" {
		m.Message = first
	}
	s.standIn(ctx, t, m.Message, len(m.Images), attachments)
}

// standIn 给还没有标题的线程顶上一个；已经有标题（含主人起的）时不动。
func (s *Service) standIn(ctx context.Context, t *thread, text string, images int, attachments []string) {
	title := s.standInTitle(ctx, text, images, attachments)
	if title == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	n, err := s.st.Q.SetThreadStandInTitle(ctx, db.SetThreadStandInTitleParams{Title: title, UpdatedAt: s.now(), ID: t.id})
	if err == nil && n > 0 {
		t.titlePending = true
		s.publish(ctx, t.id)
	}
}
