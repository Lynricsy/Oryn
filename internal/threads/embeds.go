package threads

// M51 快照入库（docs/plan-m51.md 契约 2）：orbd 在 entries.append 里以 embeds 上报助手消息里 `![…](本地媒体路径)` 的快照，
// 控制面在入库事务里写 entry_embeds 与 blob_refs，提交后走现有的 fetchBlobs 拉取 blob。第一次上报为准：重发、
// reset 重发都不覆盖（ON CONFLICT DO NOTHING）。Entry.embeds 在 REST 分页与 WS 推送里都按条目批量查出附上。

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/embedref"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
	"github.com/Lynricsy/Oryn/internal/videoposter"
)

// speechEmbeds 从主线发言中提取库文件。协调宿主不开放文件浏览，直接在控制面存快照，
// 不依赖库文件是否已经同步到沙箱。单个文件不可用时仍交付其余内容。
func (s *Service) speechEmbeds(ctx context.Context, threadID string, payload []byte, es []apigen.EntryEmbed) []apigen.EntryEmbed {
	m, ok := transcript.ParseMessage(transcript.Entry{Type: "message", Payload: payload})
	if !ok {
		return es
	}
	seen := make(map[string]bool)
	for _, tc := range m.ToolCalls {
		if tc.Name != transcript.ToolTellOwner {
			continue
		}
		var args struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(tc.Args, &args) != nil {
			continue
		}
		for _, target := range embedref.LinkTargets(args.Text) {
			if len(seen) >= embedref.MaxPerLine || len(es) >= embedref.MaxPerLine {
				return es
			}
			if !strings.HasPrefix(target, "~/library/") || len(target) > embedref.MaxTargetBytes || seen[target] || hasTarget(es, target) {
				continue
			}
			seen[target] = true
			src, err := s.lib.SnapshotSource(ctx, threadID, target)
			if err != nil || src.Size < 0 || src.Size > embedref.MaxBytes || !validSha256(src.SHA256) {
				continue
			}
			if err := s.storeLibraryBlob(ctx, src); err != nil {
				slog.Warn("threads: 保存主线文件快照失败", "thread", threadID, "err", err)
				continue
			}
			mime, _, media := embedref.MediaOfName(target)
			if !media {
				mime = "application/octet-stream"
			}
			es = append(es, apigen.EntryEmbed{Target: target, Sha256: src.SHA256, Size: src.Size, Mime: mime})
		}
	}
	return es
}

// libraryMediaOnly 报告对话的回复是不是只能显示本对话附件与共享文件：Space 协调者与两种研究员都不能读协调宿主上的文件，
// 回复里的媒体也不该来自那里。
func libraryMediaOnly(kind, research string) bool { return kind == KindSpace || research != "" }

// replyEmbeds 给这类对话（libraryMediaOnly）的一条助手消息做快照（图片语法与普通链接，不限媒体）：只认
// 文件库里本对话可见的文件（ReplySource），字节直接取自控制面的文件库。协调宿主是全部协调对话共用的沙箱、同一个账号，别的对话的文件都在里面，所以 orbd 上报的快照一概不采信。
func (s *Service) replyEmbeds(ctx context.Context, threadID string, payload []byte) []apigen.EntryEmbed {
	if s.lib == nil {
		return nil
	}
	var es []apigen.EntryEmbed
	tried := 0
	for _, target := range embedref.MessageLinkTargets(payload) {
		if !strings.HasPrefix(target, "~/library/") || len(target) > embedref.MaxTargetBytes {
			continue
		}
		if tried++; tried > embedref.MaxPerLine {
			break
		}
		src, ok, err := s.lib.ReplySource(ctx, threadID, target)
		if err != nil {
			slog.Warn("threads: 核对回复里的文件失败", "thread", threadID, "err", err)
			continue
		}
		if !ok || src.Size > embedref.MaxBytes {
			continue
		}
		if err := s.storeLibraryBlob(ctx, src); err != nil {
			slog.Warn("threads: 保存回复里的文件失败", "thread", threadID, "err", err)
			continue
		}
		mime, _, ok := embedref.MediaOfName(target)
		if !ok {
			mime = "application/octet-stream" // 普通文件：下载卡片
		}
		es = append(es, apigen.EntryEmbed{Target: target, Sha256: src.SHA256, Size: src.Size, Mime: mime, SourceThreadID: src.source()})
	}
	return es
}

// source 是快照的来源线程（Entry.embeds[].sourceThreadId）；不登记，每次下发时取自文件库。
func (src LibrarySource) source() *string {
	if src.SourceThreadID == "" {
		return nil
	}
	return &src.SourceThreadID
}

// visibleEmbeds 是给出条目快照前的最后一道检查：只能显示库文件的对话（libraryMediaOnly），快照须仍指向本对话可见的库文件，且字节就是那个文件。
// 这条规则之前入库的越界快照、文件被删除或收回共享之后的快照都不再给出。其它线程原样返回。
func (s *Service) visibleEmbeds(ctx context.Context, threadID string, libraryOnly bool, by map[string][]apigen.EntryEmbed) (map[string][]apigen.EntryEmbed, error) {
	if !libraryOnly || len(by) == 0 {
		return by, nil
	}
	if s.lib == nil {
		return nil, nil
	}
	out := make(map[string][]apigen.EntryEmbed, len(by))
	for id, es := range by {
		for _, e := range es {
			src, ok, err := s.lib.ReplySource(ctx, threadID, e.Target)
			if err != nil {
				return nil, err
			}
			if ok && src.SHA256 == e.Sha256 {
				e.SourceThreadID = src.source()
				out[id] = append(out[id], e)
			}
		}
	}
	return out, nil
}

// 只预热最终可见的快照，文件库硬链接与已经存在的 blob 无需等下载。
func (s *Service) warmVideoPosters(by map[string][]apigen.EntryEmbed) {
	for _, entries := range by {
		for _, e := range entries {
			if !strings.HasPrefix(e.Mime, "video/") || !validSha256(e.Sha256) {
				continue
			}
			var ready <-chan struct{}
			s.mu.Lock()
			if f := s.blobs[e.Sha256]; f != nil {
				ready = f.done
			}
			s.mu.Unlock()
			videoposter.Warm(s.BlobPath(e.Sha256), e.Mime, ready)
		}
	}
}

// storeLibraryBlob 文件库与转录都按不可变文件管理。优先硬链接，跨文件系统时走常规的流式校验和存储。
// 与 storeBlob 一样只按文件头嗅探内联类型，不能信任扩展名。
func (s *Service) storeLibraryBlob(ctx context.Context, src LibrarySource) error {
	if _, err := s.st.Q.GetBlob(ctx, src.SHA256); err == nil {
		return nil
	}
	f, err := os.Open(src.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	var head [512]byte
	n, err := f.ReadAt(head[:min(int64(len(head)), src.Size)], 0)
	if err != nil {
		return err
	}
	dst := s.BlobPath(src.SHA256)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	s.blobMu.Lock()
	if err := os.Link(src.Path, dst); err != nil {
		s.blobMu.Unlock()
		return s.storeBlob(ctx, src.SHA256, src.Size, f)
	}
	defer s.blobMu.Unlock()
	return s.st.Q.InsertBlob(ctx, db.InsertBlobParams{
		Sha256: src.SHA256, Size: src.Size, Mime: http.DetectContentType(head[:n]), CreatedAt: s.now(),
	})
}

// embedsByLine 校验 orbd 上报的 embeds 并按行下标分组；不合格的条目丢弃（不信任 orbd）：
// 下标须落在本批 lines 内，sha256 为 64 位小写 hex，size 在 [0, 100 MiB]，target 非空、合法 UTF-8、≤ 1024 字节，
// mime 须是按 target 扩展名得出的白名单类型。同一行同一 target 只取第一条，每行至多 embedref.MaxPerLine 条。
func embedsByLine(es []apigen.LinkCtlEntryEmbed, lines int) map[int][]apigen.EntryEmbed {
	var out map[int][]apigen.EntryEmbed
	for _, e := range es {
		if e.Line < 0 || e.Line >= lines || !validSha256(e.Sha256) || e.Size < 0 || e.Size > embedref.MaxBytes ||
			e.Target == "" || len(e.Target) > embedref.MaxTargetBytes || !utf8.ValidString(e.Target) {
			continue
		}
		if mime, _, ok := embedref.MediaOf(e.Target); !ok || mime != e.Mime {
			continue
		}
		cur := out[e.Line]
		if len(cur) >= embedref.MaxPerLine || hasTarget(cur, e.Target) {
			continue
		}
		if out == nil {
			out = map[int][]apigen.EntryEmbed{}
		}
		out[e.Line] = append(cur, apigen.EntryEmbed{Target: e.Target, Sha256: e.Sha256, Size: e.Size, Mime: e.Mime, Name: embedName(e)})
	}
	return out
}

// embedName 是 orbd 报的文件名；不是目标可能指的文件（embedref.Paths）的名字时不采信。
func embedName(e apigen.LinkCtlEntryEmbed) *string {
	if e.Name != nil && slices.ContainsFunc(embedref.Paths(e.Target), func(p string) bool { return path.Base(p) == *e.Name }) {
		return e.Name
	}
	return nil
}

func hasTarget(es []apigen.EntryEmbed, target string) bool {
	for _, e := range es {
		if e.Target == target {
			return true
		}
	}
	return false
}

func validSha256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// EmbedsOf 返回线程里这些条目 id 登记的快照（条目 id → embeds）；ids 为空时不查库。
// 不检查来源：可能是只能显示库文件的对话的，结果要再过 visibleEmbeds（分享页只有工作线程，不用）。
func EmbedsOf(ctx context.Context, q *db.Queries, threadID string, ids []string) (map[string][]apigen.EntryEmbed, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListEntryEmbeds(ctx, db.ListEntryEmbedsParams{ThreadID: threadID, EntryIds: string(encoded)})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	out := make(map[string][]apigen.EntryEmbed, len(rows))
	for _, r := range rows {
		out[r.EntryID] = append(out[r.EntryID], apigen.EntryEmbed{Target: r.Target, Sha256: r.Sha256, Size: r.Size, Mime: r.Mime, Name: r.Name})
	}
	return out, nil
}

// withEmbeds 只给消息附上快照；先按线程查主键前缀，常见的无快照线程不必收集和绑定整页消息 ID。
func (s *Service) withEmbeds(ctx context.Context, q *db.Queries, threadID string, es []Entry) error {
	var ids []string
	for i := range es {
		if es[i].Type != "message" {
			continue
		}
		if ids == nil {
			ok, err := q.HasEntryEmbeds(ctx, threadID)
			if err != nil || !ok {
				return err
			}
			ids = make([]string, 0, len(es)-i)
		}
		ids = append(ids, es[i].EntryID)
	}
	by, err := EmbedsOf(ctx, q, threadID, ids)
	if err != nil || len(by) == 0 {
		return err
	}
	row, err := q.GetThread(ctx, threadID)
	if err != nil {
		return err
	}
	if by, err = s.visibleEmbeds(ctx, threadID, libraryMediaOnly(row.Kind, derefStr(row.Research)), by); err != nil {
		return err
	}
	for i := range es {
		if es[i].Type == "message" {
			es[i].Embeds = by[es[i].EntryID]
		}
	}
	return nil
}
