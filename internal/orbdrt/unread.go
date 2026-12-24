package orbdrt

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

// 会话文件里还没有得到回答的主人消息（T28）。omp 被中断时，排着的消息会接着投进新的一轮：写进了会话，模型却没来得及读；下一个
// 进程续上会话，把它连同历史交给模型。图在这之间打了码，控制面撤回排队区已经够不着它，只能趁没有进程在写会话时改文件。

// unreadBlockHead 是控制面追加在消息末尾的附件块的开头。
const unreadBlockHead = "<oryn-attachments>"

const blobPrefix = "blob:sha256:"

type unreadPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Data string `json:"data"`
}

// sessionUnread 实现 session.unread。
func (r *Runtime) sessionUnread(p apigen.LinkCtlSessionUnreadParams) (apigen.LinkCtlSessionUnreadResult, error) {
	res := apigen.LinkCtlSessionUnreadResult{Messages: []apigen.LinkCtlUnreadMessage{}}
	if !validThreadID(p.ThreadID) {
		return res, ctlErr(link.CodeInvalidParams, "invalid threadId %q", p.ThreadID)
	}
	dir := filepath.Join(r.home, ".oryn", "threads", p.ThreadID)
	if p.SessionDir != nil && *p.SessionDir != "" {
		dir = r.resolvePath(*p.SessionDir)
	}
	if r.runner != nil {
		var err error
		if dir, err = r.underThreads(dir); err != nil {
			return res, ctlErr(link.CodeInvalidParams, "sessionDir: %v", err)
		}
	}
	if len(p.Edits) > 0 {
		if t := r.lookupThread(p.ThreadID); t != nil && t.supervised() {
			return res, ctlErr(link.CodeBusy, "the agent is running")
		}
		if err := r.editSession(dir, p.Edits); err != nil {
			return res, err
		}
	}
	files, err := sessionFiles(dir)
	if err != nil {
		return res, ctlErr("failed", "list session files: %v", err)
	}
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return res, ctlErr("failed", "read session: %v", err)
		}
		for _, m := range unreadMessages(data) {
			m.File = f
			res.Messages = append(res.Messages, m)
		}
	}
	return res, nil
}

// sessionFiles 是会话目录里的全部 *.jsonl（主会话与各子 agent），相对路径。
func sessionFiles(dir string) (out []string, err error) {
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || filepath.Ext(p) != ".jsonl" {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		out = append(out, rel)
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return out, err
}

// unreadMessages 找出没有回答的主人消息。看整棵树而不只是当前分支：主人可以切回别的分支。中断时补的空回答不算回答。
func unreadMessages(data []byte) (out []apigen.LinkCtlUnreadMessage) {
	parents := map[string]string{}
	var answers []string
	type user struct {
		id    string
		parts []unreadPart
	}
	var users []user
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		var l struct {
			Type     string  `json:"type"`
			ID       string  `json:"id"`
			ParentID *string `json:"parentId"`
			Message  *struct {
				Role       string          `json:"role"`
				StopReason string          `json:"stopReason"`
				Content    json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &l) != nil || l.ID == "" {
			continue
		}
		if l.ParentID != nil {
			parents[l.ID] = *l.ParentID
		}
		if l.Type != "message" || l.Message == nil {
			continue
		}
		parts := contentParts(l.Message.Content)
		switch l.Message.Role {
		case "assistant":
			if len(parts) > 0 || l.Message.StopReason != "aborted" && l.Message.StopReason != "error" {
				answers = append(answers, l.ID)
			}
		case "user":
			for _, p := range parts {
				if p.Type == "image" || strings.Contains(p.Text, unreadBlockHead) {
					users = append(users, user{l.ID, parts})
					break
				}
			}
		}
	}
	read := map[string]bool{}
	for _, id := range answers {
		for ; id != "" && !read[id]; id = parents[id] {
			read[id] = true
		}
	}
	for _, u := range users {
		if read[u.id] {
			continue
		}
		m := apigen.LinkCtlUnreadMessage{EntryID: u.id, Images: []string{}}
		var text []string
		for _, p := range u.parts {
			switch p.Type {
			case "text":
				text = append(text, p.Text)
			case "image":
				m.Images = append(m.Images, imageSum(p.Data))
			}
		}
		m.Text = strings.Join(text, "\n")
		out = append(out, m)
	}
	return out
}

// contentParts 读消息内容；只有文字的消息内容可以就是一个字符串。
func contentParts(raw json.RawMessage) (parts []unreadPart) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s == "" {
			return nil
		}
		return []unreadPart{{Type: "text", Text: s}}
	}
	_ = json.Unmarshal(raw, &parts)
	return parts
}

// imageSum 是图片字节的 sha256：omp 把大图存成 blobs 目录里的文件，会话里只留引用。
func imageSum(data string) string {
	if sum, ok := strings.CutPrefix(data, blobPrefix); ok {
		return sum
	}
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// editSession 按 edits 改写会话文件，先全部算好再落盘。
func (r *Runtime) editSession(dir string, edits []apigen.LinkCtlSessionEdit) error {
	byFile := map[string]map[string]apigen.LinkCtlSessionEdit{}
	for _, e := range edits {
		if !filepath.IsLocal(e.File) || filepath.Ext(e.File) != ".jsonl" {
			return ctlErr(link.CodeInvalidParams, "invalid session file %q", e.File)
		}
		if byFile[e.File] == nil {
			byFile[e.File] = map[string]apigen.LinkCtlSessionEdit{}
		}
		byFile[e.File][e.EntryID] = e
	}
	out, dropped := map[string][]byte{}, map[string]bool{}
	for f, want := range byFile {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return ctlErr("failed", "read session: %v", err)
		}
		lines := bytes.SplitAfter(data, []byte("\n"))
		for i, line := range lines {
			var h struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(line, &h) != nil {
				continue
			}
			e, ok := want[h.ID]
			if !ok {
				continue
			}
			if lines[i], err = editLine(line, e, dropped); err != nil {
				return ctlErr("failed", "edit entry %s: %v", h.ID, err)
			}
			delete(want, h.ID)
		}
		for id := range want {
			return ctlErr("failed", "entry %s is not in %s", id, f)
		}
		out[f] = bytes.Join(lines, nil)
	}
	for f, data := range out {
		if err := replaceFile(filepath.Join(dir, f), data); err != nil {
			return ctlErr("failed", "write session: %v", err)
		}
	}
	if err := r.dropBlobs(dropped); err != nil {
		return ctlErr("failed", "delete images no session uses: %v", err)
	}
	return nil
}

// editLine 换掉一条主人消息的正文、只留下 e.Images 里的图片；其余字段原样。去掉的图片的 blob 记进 dropped。
func editLine(line []byte, e apigen.LinkCtlSessionEdit, dropped map[string]bool) ([]byte, error) {
	var entry, msg map[string]json.RawMessage
	if err := json.Unmarshal(line, &entry); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(entry["message"], &msg); err != nil {
		return nil, err
	}
	text, err := json.Marshal(map[string]string{"type": "text", "text": e.Text})
	if err != nil {
		return nil, err
	}
	content := []json.RawMessage{text}
	var parts []json.RawMessage
	_ = json.Unmarshal(msg["content"], &parts) // 字符串内容没有别的部分
	image := 0
	for _, raw := range parts {
		var p unreadPart
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		switch p.Type {
		case "text":
			continue
		case "image":
			i := image
			image++
			keep := false
			for _, k := range e.Images {
				keep = keep || k == i
			}
			if !keep {
				if sum, ok := strings.CutPrefix(p.Data, blobPrefix); ok {
					dropped[sum] = true
				}
				continue
			}
		}
		content = append(content, raw)
	}
	if msg["content"], err = json.Marshal(content); err != nil {
		return nil, err
	}
	if entry["message"], err = json.Marshal(msg); err != nil {
		return nil, err
	}
	b, err := json.Marshal(entry)
	return append(b, '\n'), err
}

// replaceFile 原子换掉文件；换了 inode，会话同步据此整份重发。
func replaceFile(path string, data []byte) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".oryn-edit-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	err = errors.Join(err, f.Chmod(fi.Mode().Perm()), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// dropBlobs 从 omp 的 blobs 目录里删掉没有任何会话再引用的图片；读不全会话时一个也不删。
func (r *Runtime) dropBlobs(sums map[string]bool) error {
	if len(sums) == 0 {
		return nil
	}
	used := map[string]bool{}
	for _, root := range []string{r.threadsDir(), filepath.Join(r.ompAgentDir(), "sessions")} {
		files, err := sessionFiles(root)
		if err != nil {
			return err
		}
		for _, name := range files {
			f, err := os.Open(filepath.Join(root, name))
			if err != nil {
				return err
			}
			err = blobRefs(f, used)
			f.Close()
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	for sum := range sums {
		if used[sum] || len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
			continue
		}
		if err := os.Remove(filepath.Join(r.ompAgentDir(), "blobs", sum)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
