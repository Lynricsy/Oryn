package orbdrt

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 在新环境继续：原来的环境找不到了，控制面用自己的记录写回各线程的会话文件，agent 启动后还记得以前的对话。
//
// PUT /workspace/sessions ← tar 流（条目 `<线程 id>/<会话目录内的相对路径>`，只有普通文件）→ WorkspaceImportResult。
// 先全部写进暂存目录，流完整之后才逐个线程整目录替换，可以重来。主会话末尾追加一条说明：以前的文件不在这台机器上了。

const (
	// featureSessionRestore 是支持 PUT /workspace/sessions 的 hello 特性。
	featureSessionRestore = "session-restore"
	// renewedCustomType 是「换到了新环境」说明的 custom_message 类型（前端按它渲染）。
	renewedCustomType = "oryn-environment-renewed"
)

// keptFileRecord 与控制面 orbs.KeptFileRecord 相同。
const keptFileRecord = "ORYN.kept"

// renewSkippedDir 与控制面 orbs.RenewSkippedDir 相同。
const renewSkippedDir = ".skipped"

const renewedText = "[Oryn] This conversation now runs in a new, empty environment. The previous one could not be reached, and its files are not here: " +
	"files outside the repository, installed packages and running processes. " +
	"Attachments the user sent earlier are back at the same paths. " +
	"If the project has a repository it was cloned again and the project setup ran again. " +
	"%s " +
	"%s\n" +
	"Before relying on anything created or changed earlier in this conversation, check that it exists."

// renewNoteEntry 与控制面 orbs.RenewNoteEntry 相同：没推送的代码各自怎么样了。
const renewNoteEntry = ".note"

const (
	codeLostText  = "Commits that were not pushed and uncommitted changes are gone."
	localKeptText = "local:// files and the full text of long tool outputs are back at the same addresses, as they were when Oryn last saved them; something written shortly before the environment was lost may be missing."
	localLostText = "local:// files and the full text of long tool outputs are gone."
)

func (r *Runtime) handleSessionRestore(w http.ResponseWriter, req *http.Request) {
	if !r.wsLock(w, req) {
		return
	}
	defer r.wsArchiveMu.Unlock()
	res, err := r.restoreSessions(req.Body, time.Now())
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			err = errf(http.StatusInsufficientStorage, "disk_full", "%v", err)
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (r *Runtime) restoreSessions(body io.Reader, now time.Time) (apigen.WorkspaceImportResult, error) {
	var res apigen.WorkspaceImportResult
	stage := filepath.Join(r.tmpDir(), "session-restore")
	if err := os.RemoveAll(stage); err != nil {
		return res, err
	}
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return res, err
	}
	defer os.RemoveAll(stage)
	var threads []string
	kept, skipped, code := map[string]bool{}, map[string][]string{}, codeLostText
	tr := tar.NewReader(body)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return res, badRequest("read sessions: %v", err)
		}
		if h.Name == renewNoteEntry {
			b, err := io.ReadAll(tr)
			if err != nil {
				return res, badRequest("read sessions: %v", err)
			}
			code = string(b)
			continue
		}
		id, rel, ok := strings.Cut(h.Name, "/")
		if id == renewSkippedDir {
			var list []string
			if err := json.NewDecoder(tr).Decode(&list); err != nil {
				return res, badRequest("invalid %q: %v", h.Name, err)
			}
			skipped[rel] = list
			continue
		}
		if h.Typeflag != tar.TypeReg || !ok || !validThreadID(id) || !filepath.IsLocal(rel) {
			return res, badRequest("invalid session entry %q", h.Name)
		}
		dst := filepath.Join(stage, id, filepath.FromSlash(rel))
		if _, err := os.Stat(filepath.Join(stage, id)); errors.Is(err, os.ErrNotExist) {
			threads = append(threads, id)
		}
		if err := writeSession(dst, tr); err != nil {
			return res, err
		}
		if h.PAXRecords[keptFileRecord] != "" {
			kept[id] = true
			if err := os.Chtimes(dst, h.ModTime, h.ModTime); err != nil {
				return res, err
			}
		}
		res.Files++
		res.Bytes += h.Size
	}
	if err := os.MkdirAll(r.threadsDir(), 0o755); err != nil {
		return res, err
	}
	for _, id := range threads {
		dir := filepath.Join(stage, id)
		if main, err := latestSessionFile(dir); err != nil {
			return res, err
		} else if main != "" {
			if _, err := appendNote(main, now, renewedNote(kept[id], skipped[id], code)); err != nil {
				return res, err
			}
		}
		dst := filepath.Join(r.threadsDir(), id)
		if err := os.RemoveAll(dst); err != nil {
			return res, err
		}
		if err := os.Rename(dir, dst); err != nil {
			return res, err
		}
	}
	var err error
	res.MissingBlobs, err = r.wsMissingBlobs()
	return res, err
}

func renewedNote(kept bool, skipped []string, code string) sessionNote {
	local := localLostText
	if kept {
		local = localKeptText
		if len(skipped) > 0 {
			local += fmt.Sprintf(" These could not be read back and are missing: %q.", skipped)
		}
	}
	return sessionNote{
		toolText:    "The environment this tool call was running in was lost. Its result was lost too; the tool may have partially executed.",
		toolDetails: map[string]any{"orynInterrupted": true},
		customType:  renewedCustomType,
		content:     fmt.Sprintf(renewedText, local, code),
		details:     func(tools []interruptedTool) map[string]any { return map[string]any{"interruptedTools": tools} },
	}
}

// writeSession 写一个会话文件并落盘：控制面随后按「写回的内容完整」接着同步，截断的文件会让它丢掉后面的记录。
func writeSession(dst string, src io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, src)
	return errors.Join(err, f.Sync(), f.Close())
}
