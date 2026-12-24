package orbdrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 重写 ~/.omp/agent 之前，给 orb 里改过的文件留底（docs/protocol.md「orb 里改过的全局配置」）。
//
// 判断「改过」靠上次写进去时记下的哈希（ompState），不与这次要写的内容比：控制面自己的更新不算。每个文件写之前先把将要写的
// 哈希记成 Next，写到一半退出后，盘上是新是旧都认得出是控制面的版本。
//
// 顺序：读出 → 交给控制面（加密写库、读回核对）→ 哈希对上 → 才换掉。换的时候旧文件先硬链接到 ~/.oryn/config-held，换完再核对一次：
// agent 在读出与换掉之间又写过的，那份内容还在，再留一次底。

const (
	// configHeldDir 放换下来、还没确认留好底的原文，相对 $HOME/.oryn。它随工作区归档走。
	configHeldDir = "config-held"
	// configKeepBatch 是一次 ctl 请求里原文与新版本的合计上限。
	configKeepBatch = 8 << 20
	// maxCreatedFiles 是一轮里最多给多少个新文件留底：它们留在原处，不会因此丢失。
	maxCreatedFiles = 500

	reasonConfigTooLarge   = "too_large"
	reasonConfigUnreadable = "unreadable"
	reasonConfigFailed     = "failed"
)

// configKeepTimeout 是一轮留底的总时限：控制面写不进库时不能一直拦着环境启动。变量仅为测试可调小。
var configKeepTimeout = 15 * time.Second

// ompFileState 是一个下发文件的内容哈希。Sum 为空表示不知道上次写的是什么（留底失败而保留下来的旧文件），按改过处理。
type ompFileState struct {
	Sum  string `json:"sum"`
	Next string `json:"next,omitempty"`
}

// ompState 记着写进 agent 目录的每个文件是什么内容。它与清单分开存：旧版 orbd 只认得清单的旧格式。
type ompState struct {
	Files map[string]ompFileState `json:"files"`
	// Local 是控制面没有的文件里已经处理过的内容（留过底，或由 setup 脚本生成），内容没变就不再上报。
	Local map[string]string `json:"local,omitempty"`
}

func (r *Runtime) ompManifestPath() string {
	return filepath.Join(r.home, ".oryn", "omp-home.manifest.json")
}

func (r *Runtime) ompStatePath() string {
	return filepath.Join(r.home, ".oryn", "omp-home.state.json")
}

func (r *Runtime) loadOmpState() ompState {
	var st ompState
	if b, err := os.ReadFile(r.ompStatePath()); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Files == nil {
		st.Files = map[string]ompFileState{}
	}
	if st.Local == nil {
		st.Local = map[string]string{}
	}
	return st
}

func (r *Runtime) saveOmpState(st ompState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(r.ompStatePath(), b, 0o600)
}

func sumHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// heldFile 是一份要留底的原文。
type heldFile struct {
	path    string // 相对 agent 目录
	kind    apigen.ConfigCopyKind
	content []byte
	sum     string
	used    []byte // 将要写入的版本；nil = 控制面已删除
	left    string // 来自 config-held 的残留时，它的绝对路径
	reason  string // 没能留底的原因；空 = 已留好
}

// ompWrite 是一次写 agent 目录的计划。
type ompWrite struct {
	st   ompState
	prev []string
	// legacy 是清单的修改时间：旧版 orbd 没有记哈希，改得比清单晚的文件按改过处理（清单在全部文件之后写）。零值 = 没有清单。
	legacy time.Time
	next   map[string][]byte
	// seen 是判断时读到的各个文件的内容哈希；same 是其中与将要写入的完全相同、不必重写的。
	seen map[string]string
	same map[string]bool
}

func (r *Runtime) newOmpWrite(next map[string][]byte) *ompWrite {
	w := &ompWrite{st: r.loadOmpState(), next: next, seen: map[string]string{}, same: map[string]bool{}}
	if fi, err := os.Stat(r.ompManifestPath()); err == nil {
		w.legacy = fi.ModTime()
	}
	if b, err := os.ReadFile(r.ompManifestPath()); err == nil {
		_ = json.Unmarshal(b, &w.prev)
	}
	return w
}

// blocks 报告留在原处的 p 会不会挡住将要写入的某个路径（文件换成目录，或反过来）。
func (w *ompWrite) blocks(p string) bool {
	for n := range w.next {
		if strings.HasPrefix(n, p+"/") || strings.HasPrefix(p, n+"/") {
			return true
		}
	}
	return false
}

// localChanges 找出 orb 里改过的下发文件，顺带记下各文件现在的哈希。第一次下发时盘上的是镜像自带的，不算改过。
func (r *Runtime) localChanges(w *ompWrite) []heldFile {
	base := r.ompAgentDir()
	paths := slices.Clone(w.prev)
	known := make(map[string]bool, len(w.prev))
	for _, p := range w.prev {
		known[p] = true
	}
	for p := range w.next {
		if !known[p] {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	var out []heldFile
	for _, p := range paths {
		abs, err := relUnder(base, p)
		if err != nil {
			continue
		}
		data, delivered := w.next[p]
		f := heldFile{path: p, kind: apigen.ConfigCopyModified, used: data}
		fi, err := os.Stat(abs)
		if err == nil && !fi.Mode().IsRegular() || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		var b []byte
		if err == nil {
			b, err = os.ReadFile(abs)
		}
		if err != nil {
			f.reason = reasonConfigUnreadable
			out = append(out, f)
			continue
		}
		f.content, f.sum = b, sumHex(b)
		w.seen[p] = f.sum
		if delivered && bytes.Equal(data, b) {
			w.same[p] = true
			continue
		}
		rec, has := w.st.Files[p]
		switch {
		case w.legacy.IsZero(), has && (f.sum == rec.Sum || f.sum == rec.Next), !has && known[p] && !fi.ModTime().After(w.legacy):
			continue
		case len(b) > agentcfg.MaxFileSize:
			f.reason = reasonConfigTooLarge
		}
		out = append(out, f)
	}
	return out
}

// createdDirs / createdFile 是 Core 会从 agent 目录读取的配置；其余（会话、缓存、数据库、锁）是运行时数据，不看。
var createdDirs = []string{
	"skills", "managed-skills", "commands", "rules", "agents", "prompts", "role-prompts", "instructions",
	"extensions", "hooks", "tools", "themes",
}

func createdFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".yml", ".yaml":
		return true
	}
	return name == "mcp.json" || name == ".mcp.json" || name == "lsp.json" || name == "keybindings.json"
}

// createdFiles 列出控制面没有下发过、内容也没有处理过的配置文件。太大或读不出的跳过：它们留在原处，不会因此丢失。
func (r *Runtime) createdFiles(w *ompWrite) []heldFile {
	base := r.ompAgentDir()
	known := make(map[string]bool, len(w.prev)+len(w.next))
	for _, p := range w.prev {
		known[p] = true
	}
	for p := range w.next {
		known[p] = true
	}
	var out []heldFile
	add := func(rel string) {
		if known[rel] || agentcfg.Excluded(rel) || strings.HasPrefix(filepath.Base(rel), ".orbd-") || len(out) >= maxCreatedFiles {
			return
		}
		abs := filepath.Join(base, filepath.FromSlash(rel))
		fi, err := os.Lstat(abs)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > configKeepBatch {
			return
		}
		b, err := os.ReadFile(abs)
		if err != nil {
			return
		}
		if sum := sumHex(b); w.st.Local[rel] != sum {
			out = append(out, heldFile{path: rel, kind: apigen.ConfigCopyCreated, content: b, sum: sum})
		}
	}
	des, _ := os.ReadDir(base)
	for _, de := range des {
		if de.Type().IsRegular() && createdFile(de.Name()) {
			add(de.Name())
		}
		if !de.IsDir() || !slices.Contains(createdDirs, de.Name()) {
			continue
		}
		_ = filepath.WalkDir(filepath.Join(base, de.Name()), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // 读不了的目录跳过
			}
			rel, err := filepath.Rel(base, p)
			if err != nil {
				return nil //nolint:nilerr // 不会发生：p 在 base 之下
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if agentcfg.Excluded(rel) || len(out) >= maxCreatedFiles {
					return filepath.SkipDir
				}
				return nil
			}
			add(rel)
			return nil
		})
	}
	return out
}

// leftovers 列出 config-held 里没确认留好底的原文；内容与换下来时登记的一致、已经不需要的直接清掉。
func (r *Runtime) leftovers() []heldFile {
	root := filepath.Join(r.home, ".oryn", configHeldDir)
	des, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []heldFile
	for _, de := range des {
		dir := filepath.Join(root, de.Name())
		done, _ := strings.CutPrefix(de.Name(), "done-")
		done, _, _ = strings.Cut(done, "-")
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return nil //nolint:nilerr // 读不了的留着，下一轮再看
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil //nolint:nilerr // 同上
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return nil //nolint:nilerr // 不会发生
			}
			sum := sumHex(b)
			if sum == done {
				_ = os.Remove(p)
				return nil
			}
			out = append(out, heldFile{path: filepath.ToSlash(rel), kind: apigen.ConfigCopyModified, content: b, sum: sum, left: p})
			return nil
		})
		_ = removeEmptyDirs(dir)
		_ = os.Remove(dir)
	}
	_ = os.Remove(root)
	return out
}

// keepConfig 把 files 交给控制面留底，没留成的在 reason 里写明。一次请求失败后不再试其余的。reset 表示新的一轮：控制面清掉
// 这台 orb 上一轮没能留底的记录。
func (r *Runtime) keepConfig(ctx context.Context, files []heldFile, archiving, reset bool) {
	if len(files) == 0 && !(reset && r.configUnsaved) {
		return
	}
	if reset {
		r.configUnsaved = false
	}
	first := true
	send := func(batch []int) error {
		p := apigen.LinkCtlConfigKeepParams{Files: make([]apigen.LinkCtlConfigKeepFile, 0, len(batch))}
		if first && reset {
			p.First = new(true)
		}
		if archiving {
			p.Archiving = new(true)
		}
		for _, i := range batch {
			f := &files[i]
			kf := apigen.LinkCtlConfigKeepFile{Path: f.path, Kind: f.kind}
			if f.reason != "" {
				kf.Error = &f.reason
			} else {
				kf.ContentB64 = new(base64.StdEncoding.EncodeToString(f.content))
				if f.used != nil {
					kf.UsedB64 = new(base64.StdEncoding.EncodeToString(f.used))
				}
			}
			p.Files = append(p.Files, kf)
		}
		first = false
		c := r.current()
		if c == nil {
			return errors.New("not connected to the control plane")
		}
		var res apigen.LinkCtlConfigKeepResult
		if err := c.ctl.Call(ctx, string(apigen.MethodConfigKeep), p, &res); err != nil {
			return err
		}
		if res.NoThread != nil && *res.NoThread {
			return nil // 预热池等没有线程的 orb：没有人改过，也没有人看
		}
		if len(res.Files) != len(batch) {
			return fmt.Errorf("%d results for %d files", len(res.Files), len(batch))
		}
		for n, i := range batch {
			f, got := &files[i], res.Files[n]
			switch {
			case f.reason != "":
			case got.Error != nil:
				f.reason = *got.Error
			case got.Sha256 == nil || *got.Sha256 != f.sum:
				f.reason = reasonConfigFailed
			}
		}
		return nil
	}
	fail := func(from int, err error) {
		r.log.Warn("config.keep failed; locally changed omp config is left in place", "err", err)
		for i := from; i < len(files); i++ {
			if files[i].reason == "" {
				files[i].reason = reasonConfigFailed
			}
		}
	}
	var batch []int
	size := 0
	for i := range files {
		n := len(files[i].content) + len(files[i].used)
		if len(batch) > 0 && size+n > configKeepBatch {
			if err := send(batch); err != nil {
				fail(batch[0], err)
				batch = nil
				break
			}
			batch, size = batch[:0], 0
		}
		batch, size = append(batch, i), size+n
	}
	if len(batch) > 0 || first {
		if err := send(batch); err != nil && len(batch) > 0 {
			fail(batch[0], err)
		}
	}
	r.configUnsaved = r.configUnsaved || slices.ContainsFunc(files, func(f heldFile) bool { return f.reason != "" })
}

// aside 把 abs（agent 目录里的 rel）换下来的原文放进 config-held，返回它的新位置。sum 是预计的内容：非空时目录名带着它，之后
// 发现内容没有再变就可以直接删。硬链接让换掉之前最后一刻的写入也留得住；文件系统不支持时改用移动。
func (r *Runtime) aside(abs, rel, sum string) (string, error) {
	name := fmt.Sprintf("keep-%d", time.Now().UnixNano())
	if sum != "" {
		name = fmt.Sprintf("done-%s-%d", sum, time.Now().UnixNano())
	}
	dst := filepath.Join(r.home, ".oryn", configHeldDir, name, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", err
	}
	if fi, err := os.Lstat(abs); err != nil || !fi.Mode().IsRegular() || os.Link(abs, dst) != nil {
		if err := os.Rename(abs, dst); err != nil {
			r.dropHeld(dst)
			return "", err
		}
	}
	return dst, nil
}

// swapFile 把 agent 目录里的 rel 换成 data（nil = 删掉）。sum 是换之前读到、已经留好底或本来就是控制面下发的内容；换下来的
// 与它不同，说明 agent 刚刚又写过，补留一次底，没留成的原文放在 config-held。sum 为空表示没能留底：原文就放在那里，下一轮再留。
func (r *Runtime) swapFile(ctx context.Context, rel, sum string, data []byte, mode os.FileMode) error {
	abs, err := relUnder(r.ompAgentDir(), rel)
	if err != nil {
		return err
	}
	old, err := r.aside(abs, rel, sum)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
		return err
	}
	if data == nil {
		err = os.Remove(abs)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			err = nil
		}
	} else {
		err = writeFileAtomic(abs, data, mode)
	}
	if err != nil || old == "" || sum == "" {
		return err
	}
	b, err := os.ReadFile(old)
	if err != nil {
		return nil //nolint:nilerr // 原文还在 config-held，下一轮再处理
	}
	if got := sumHex(b); got != sum {
		late := []heldFile{{path: rel, kind: apigen.ConfigCopyModified, content: b, sum: got, used: data}}
		r.keepConfig(ctx, late, false, false)
		if late[0].reason != "" {
			return nil
		}
	}
	r.dropHeld(old)
	return nil
}

// dropHeld 删掉 config-held 里已经不需要的一份与变空的目录。
func (r *Runtime) dropHeld(p string) {
	root := filepath.Join(r.home, ".oryn", configHeldDir)
	_ = os.Remove(p)
	for d := filepath.Dir(p); strings.HasPrefix(d, root); d = filepath.Dir(d) {
		if os.Remove(d) != nil {
			break
		}
	}
}

// seedLocalConfig 把此刻控制面没有的配置文件登记为已处理：它们由刚跑完的 setup 脚本生成，每台新 orb 都会再生成一遍。
func (r *Runtime) seedLocalConfig() {
	r.ompMu.Lock()
	defer r.ompMu.Unlock()
	w := r.newOmpWrite(nil)
	files := r.createdFiles(w)
	if len(files) == 0 {
		return
	}
	for _, f := range files {
		w.st.Local[f.path] = f.sum
	}
	if err := r.saveOmpState(w.st); err != nil {
		r.log.Warn("record setup-generated omp config failed", "err", err)
	}
}

// writeOmpFiles 是写 agent 目录的主体：先给改过的留底，再换成 next。没留好底的文件留在原处不动；必须立即生效的
// （agentcfg.Enforced）与挡住新路径的例外：换成控制面的版本，原文挪到 config-held。
func (r *Runtime) writeOmpFiles(next map[string][]byte, files []apigen.LinkCtlOmpHomeFile) error {
	w := r.newOmpWrite(next)
	changed := r.localChanges(w)
	ctx, cancel := context.WithTimeout(context.Background(), configKeepTimeout)
	defer cancel()
	stay := map[string]bool{} // 没留好底、留在原处的
	hold := map[string]bool{} // 没留好底、换下来放进 config-held 的
	if r.cfg.Coordinator {
		changed = nil // 协调宿主的配置由控制面按 Bot 生成，不是主人的 orb
	} else {
		n := len(changed)
		held := r.leftovers()
		for i := range held {
			held[i].used = next[held[i].path]
		}
		changed = append(append(changed, held...), r.createdFiles(w)...)
		r.keepConfig(ctx, changed, false, true)
		for i, f := range changed {
			switch {
			case f.reason == "" && f.left != "":
				r.dropHeld(f.left)
			case f.reason == "" && f.kind == apigen.ConfigCopyCreated:
				w.st.Local[f.path] = f.sum
			case f.reason != "" && i < n && (agentcfg.Enforced(f.path) || w.blocks(f.path)):
				hold[f.path] = true
			case f.reason != "" && i < n:
				stay[f.path] = true
			}
		}
	}
	// 写之前先记下将要写的内容：写到一半退出时，盘上是新是旧都认得出
	st := ompState{Files: map[string]ompFileState{}, Local: w.st.Local}
	for _, p := range w.prev {
		if rec, ok := w.st.Files[p]; ok {
			st.Files[p] = rec
		}
	}
	dirty := false
	for p, data := range next {
		if !w.same[p] && !stay[p] {
			st.Files[p] = ompFileState{Sum: w.st.Files[p].Sum, Next: sumHex(data)}
			dirty = true
		}
	}
	if dirty {
		if err := r.saveOmpState(st); err != nil {
			return err
		}
	}
	sumOf := func(p string) string {
		if hold[p] {
			return ""
		}
		return w.seen[p]
	}
	delivered := make(map[string]bool, len(next))
	for p := range next {
		delivered[p] = true
	}
	list := make([]string, 0, len(files))
	for _, p := range w.prev {
		switch {
		case delivered[p]:
		case stay[p]:
			list = append(list, p) // 仍记在清单里：留好底之后再删
		default:
			if _, err := relUnder(r.ompAgentDir(), p); err != nil {
				continue
			}
			if err := r.swapFile(ctx, p, sumOf(p), nil, 0); err != nil {
				return fmt.Errorf("删除已移除的配置文件 %s: %w", p, err)
			}
			delete(st.Files, p)
		}
	}
	if err := clearEmptyBlockers(r.ompAgentDir(), w.prev, files); err != nil {
		return err
	}
	for _, f := range files {
		p := f.Path
		list = append(list, p)
		if stay[p] {
			st.Files[p] = ompFileState{Sum: w.st.Files[p].Sum}
			continue
		}
		mode := os.FileMode(f.Mode) & os.ModePerm
		if mode == 0 {
			mode = 0o644
		}
		abs, err := relUnder(r.ompAgentDir(), p)
		if err == nil {
			if w.same[p] {
				err = os.Chmod(abs, mode)
			} else {
				err = r.swapFile(ctx, p, sumOf(p), next[p], mode)
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		st.Files[p] = ompFileState{Sum: sumHex(next[p])}
	}
	if err := r.saveOmpState(st); err != nil {
		return err
	}
	b, _ := json.Marshal(list)
	return writeFileAtomic(r.ompManifestPath(), b, 0o600)
}

// clearEmptyBlockers 删掉旧文件移走之后剩下的空目录，它们与这次要写的某个文件同名；目录里还有别的文件时不动，之后的写入照旧报错。
func clearEmptyBlockers(base string, prev []string, files []apigen.LinkCtlOmpHomeFile) error {
	for _, f := range files {
		if !slices.ContainsFunc(prev, func(p string) bool { return strings.HasPrefix(p, f.Path+"/") }) {
			continue
		}
		abs, err := relUnder(base, f.Path)
		if err != nil {
			return err
		}
		if fi, err := os.Lstat(abs); err == nil && fi.IsDir() {
			_ = removeEmptyDirs(abs)
			_ = os.Remove(abs)
		}
	}
	return nil
}

// keepBeforeArchive 在保存工作区时给改过的下发文件留底：它们不进归档（新 orb 上由控制面重写），不留就随这台 orb 一起没了。
// 返回没能留底的路径。此时 orbd 以外的进程都已暂停，留底之后不会再变。
func (r *Runtime) keepBeforeArchive(ctx context.Context) []string {
	r.ompMu.Lock()
	defer r.ompMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, configKeepTimeout)
	defer cancel()
	files := r.localChanges(r.newOmpWrite(nil))
	r.keepConfig(ctx, files, true, true)
	var out []string
	for _, f := range files {
		if f.reason != "" {
			out = append(out, f.path)
		}
	}
	return out
}
