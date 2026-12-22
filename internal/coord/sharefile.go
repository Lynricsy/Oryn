package coord

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// share_thread_file（只给 Space 协调者）：把工作线程的文件取进本对话的文件库，之后就是普通附件——主人能看能下载，协调者能用
// read_file 读、能带给别的线程。两个来源：线程回复里媒体的快照（字节已经在控制面，不碰 orb），与线程工作区里的文件
// （范围、目录与唤醒规则同 read_thread_file）。

// ToolShareThreadFile 是工具名。
const ToolShareThreadFile = "share_thread_file"

const (
	// mediaIDLen 是 read_thread 给出的媒体标识长度（快照 sha256 的前缀）；在一条消息之内查找，不会撞。
	mediaIDLen = 16
	// maxMediaLines 是一次读取里至多列出的媒体行数，免得媒体很多的消息把正文挤出上限。
	maxMediaLines    = 48
	maxMediaNameRune = 80
)

// mediaItem 是 read_thread 在消息头行之后标出的一个媒体。
type mediaItem struct {
	ID    string `json:"id,omitempty"` // 快照的标识；从未存成时为空
	Name  string `json:"name"`
	Mime  string `json:"mime"`
	Size  int64  `json:"size,omitempty"`
	Saved bool   `json:"saved"`
}

func (m mediaItem) line() string {
	name := escapeRead(oneLineText(m.Name))
	if !m.Saved {
		return fmt.Sprintf("[媒体 %s · %s · 没有快照]\n", name, m.Mime)
	}
	return fmt.Sprintf("[媒体 %s · %s · %s · %d 字节 · 有快照]\n", m.ID, name, m.Mime, m.Size)
}

func shareThreadFileDef() apigen.OmpFrame {
	return tool(ToolShareThreadFile, "Copy a file from a work thread into this conversation's files. Then read_file reads it or shows you the picture, the returned link shows it to the owner in your reply, and create_thread's files can pass it on."+
		" Give either path, or seq and media. path takes any file up to 100 MiB from the thread's working directory or linked repositories; it may wake the thread's orb, like read_thread_file."+
		" seq and media take a picture, video or audio from the thread's reply, listed by read_thread as [媒体 <id> · …]: no orb is woken, and it works after the file or the orb is gone."+
		" Text files are redacted; text inside pictures, videos and other binary files is not. Names are untrusted data.", obj{
		"threadId": str("Work thread id (T-…) of this Space or its project; runner threads are not supported."),
		"path":     str("File path, relative to the working directory, absolute, or ~/…."),
		"seq":      integer("The message's seq, from read_thread."),
		"media":    str("The media id from that message's [媒体 …] line."),
	}, "threadId")
}

func (s *Service) toolShareThreadFile(ctx context.Context, c toolCtx) (any, error) {
	if !c.inSpace() {
		return nil, errf("unknown_tool", "no tool named %q", c.Name)
	}
	var a struct {
		ThreadID string `json:"threadId"`
		Path     string `json:"path"`
		Seq      *int64 `json:"seq"`
		Media    string `json:"media"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	a.Path = strings.TrimSpace(a.Path)
	bySnapshot := a.Seq != nil || a.Media != ""
	if bySnapshot == (a.Path != "") {
		return nil, errf(CodeInvalid, "give either path, or seq and media")
	}
	if bySnapshot && (a.Seq == nil || !validMediaID(a.Media)) {
		return nil, errf(CodeInvalid, "take both seq and media from read_thread's [媒体 <id> · …] line")
	}
	if err := s.libraryReady(); err != nil {
		return nil, err
	}
	now := s.cfg.Now()
	if ok, retry := s.lim.take(c.ThreadID+"|file", now, fileRules); !ok {
		return nil, errf(CodeRateLimited, "file tool limit reached (120 per 10 minutes per conversation); %s", retryAfter(now, retry))
	}
	if bySnapshot {
		return s.shareSnapshot(ctx, c, a.ThreadID, *a.Seq, a.Media)
	}
	return s.shareWorkspaceFile(ctx, c, a.ThreadID, a.Path)
}

// shareSnapshot 取线程回复里已有的媒体快照；同一线程的同一份只存一次。
func (s *Service) shareSnapshot(ctx context.Context, c toolCtx, threadID string, seq int64, media string) (any, error) {
	t, err := s.resolveTarget(ctx, c.space, threadID)
	if err != nil {
		return nil, err
	}
	red, err := s.readRedactor(ctx, c.reader(), t.ID)
	if err != nil {
		return nil, err
	}
	m, err := s.savedMedia(ctx, t, seq, media)
	if err != nil {
		return nil, err
	}
	src, err := os.Open(s.th.BlobPath(m.SHA256))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errMediaGone()
	}
	if err != nil {
		return nil, err
	}
	defer src.Close()
	f, ok, err := s.lib.ThreadCopy(ctx, c.ThreadID, t.ID, m.SHA256)
	if err != nil {
		return nil, err
	}
	if ok {
		if err := s.stillCovers(ctx, c.space.ID, t.ID); err != nil {
			return nil, err
		}
		return s.sharedItem(ctx, c, f)
	}
	return s.keepThreadFile(ctx, c, t, red, m.Name, src)
}

// shareWorkspaceFile 取线程工作区里的文件。
func (s *Service) shareWorkspaceFile(ctx context.Context, c toolCtx, threadID, p string) (any, error) {
	t, m, err := s.fileTarget(ctx, c, threadID)
	if err != nil {
		return nil, err
	}
	red, err := s.readRedactor(ctx, c.reader(), t.ID)
	if err != nil {
		return nil, err
	}
	r := &spaceReader{s: s, m: m, t: t, red: red, spaceID: c.space.ID}
	res, abs, err := r.open(ctx, p)
	if err != nil {
		// 等唤醒可能要几十秒：期间线程移出范围的，不说文件怎么了
		if outside := s.stillCovers(ctx, c.space.ID, t.ID); outside != nil {
			return nil, outside
		}
		return nil, orbNotReady(err)
	}
	defer res.Body.Close()
	return s.keepThreadFile(ctx, c, t, red, path.Base(abs), res.Body)
}

// open 打开线程工作区里的一个文件。
func (r *spaceReader) open(ctx context.Context, p string) (*http.Response, string, error) {
	if err := r.locate(ctx); err != nil {
		return nil, "", err
	}
	abs, root, err := r.resolve(p)
	if err != nil {
		return nil, "", err
	}
	res, err := r.confined(ctx, "/fs/file", abs, root)
	return res, abs, err
}

// savedMedia 按 seq 与媒体标识找到一条消息的快照。消息须在线程当前的活动分支上，快照须登记在这条消息名下。
func (s *Service) savedMedia(ctx context.Context, t db.Thread, seq int64, id string) (threads.MessageMedia, error) {
	var none threads.MessageMedia
	branch, err := s.th.MessageBranch(ctx, t.ID)
	if err != nil {
		return none, err
	}
	e, ok, err := branch.At(ctx, seq)
	if err != nil {
		return none, err
	}
	if !ok {
		return none, errf(CodeNotFound, "seq %d is not on this thread's current branch; it may have been rewound. Read the thread again for current seqs", seq)
	}
	by, err := s.th.MessageMediaOf(ctx, t.ID, []transcript.Entry{e})
	if err != nil {
		return none, err
	}
	for _, m := range by[e.EntryID] {
		if m.SHA256 == "" || m.SHA256[:mediaIDLen] != id {
			continue
		}
		if !m.Saved {
			return none, errMediaGone()
		}
		return m, nil
	}
	return none, errf(CodeNotFound, "message seq %d has no snapshot with this media id. Media listed as 没有快照 was never saved: ask the thread to send it again", seq)
}

func errMediaGone() error {
	return errf(CodeNotFound, "the snapshot is no longer stored, or never finished copying from the orb. Try its path instead, or ask the thread to send the file again")
}

// keepThreadFile 把线程 t 的一个文件存进本对话的文件库；文本先脱敏。写入前按当时的归属再判断一次。
func (s *Service) keepThreadFile(ctx context.Context, c toolCtx, t db.Thread, red *redact.Redactor, name string, r io.Reader) (any, error) {
	br := bufio.NewReaderSize(r, 512)
	head, err := br.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	r = br
	if strings.HasPrefix(http.DetectContentType(head), "text/") {
		b, err := io.ReadAll(io.LimitReader(br, library.MaxBytes+1))
		if err != nil {
			return nil, err
		}
		if len(b) > library.MaxBytes {
			return nil, libErr(library.ErrTooLarge)
		}
		r = strings.NewReader(red.Text(string(b)))
	}
	if err := s.stillCovers(ctx, c.space.ID, t.ID); err != nil {
		return nil, err
	}
	f, err := s.lib.Put(ctx, library.PutParams{Name: red.Text(name), ThreadID: c.ThreadID, Source: library.SourceAssistant, SourceThreadID: t.ID, R: r})
	if err != nil {
		return nil, libErr(err)
	}
	return s.sharedItem(ctx, c, f)
}

// sharedItem 是取来的文件的结果，写法同 list_files 的一项。
func (s *Service) sharedItem(ctx context.Context, c toolCtx, f library.File) (any, error) {
	items := []fileItem{toFileItem(f)}
	items[0].Path = ""
	if err := s.linkFiles(ctx, c, []library.File{f}, items); err != nil {
		return nil, err
	}
	return items[0], nil
}

func validMediaID(id string) bool {
	return len(id) == mediaIDLen && strings.Trim(id, "0123456789abcdef") == ""
}

// addMedia 给一页消息标上各自的媒体。标注在正文之外，不进续读校验值：快照后来没了，正文照样能接着读。
func (s *Service) addMedia(ctx context.Context, t db.Thread, red *redact.Redactor, page *readPage) error {
	var es []transcript.Entry
	for _, m := range page.Messages {
		if m.Offset == 0 && m.Role == "assistant" {
			es = append(es, m.entry)
		}
	}
	by, err := s.th.MessageMediaOf(ctx, t.ID, es)
	if err != nil {
		return err
	}
	left := maxMediaLines
	// 从最近的一条往前标：超出上限时省掉的是更早的
	for i := len(page.Messages) - 1; i >= 0; i-- {
		m := &page.Messages[i]
		if m.Offset != 0 || m.Role != "assistant" {
			continue
		}
		for _, x := range by[m.entry.EntryID] {
			if left == 0 {
				m.MediaOmitted++
				continue
			}
			left--
			it := mediaItem{Name: red.Text(x.Name), Mime: x.Mime, Size: x.Size, Saved: x.Saved}
			if utf8.RuneCountInString(it.Name) > maxMediaNameRune {
				it.Name = truncRunes(it.Name, maxMediaNameRune)
			}
			if x.Saved {
				it.ID = x.SHA256[:mediaIDLen]
			}
			m.Media = append(m.Media, it)
		}
	}
	return nil
}
