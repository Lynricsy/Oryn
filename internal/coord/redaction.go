package coord

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/stats"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// Space 协调者读到的线程内容先脱敏（M56）。Core 只把 @s: 密钥遮成别名，env 密钥、按格式可认的凭据与主人用 `!` 跑的
// 命令在库里都是明文，所以控制面自己遮。顺序固定：取原文 → 脱敏 → 截断 / 分页 → wrapUntrusted。

// ThreadSecretSource 给出线程引用的对话密钥（*secrets.ChatSecrets 实现）。任一条解不开必须返回错误，不能跳过：
// 少一个值就会把它的明文交给协调者。
type ThreadSecretSource interface {
	ThreadSecretsStrict(ctx context.Context, threadID string) ([]secrets.ChatValue, error)
	// NamedStrict 给出全部命名密钥（全局与每个项目的），不看谁引用过。
	NamedStrict(ctx context.Context) ([]secrets.ChatValue, error)
}

// VaultSource 给出密钥库里全部保密条目的明文（名称 → 值），含全局与各项目下发的 env 密钥；同样不能跳过解不开的条目。
type VaultSource interface {
	AllStrict(ctx context.Context) (map[string]string, error)
}

// SetReadSecrets 设置按值脱敏的取值来源；须在服务对外可用之前调用。为 nil 的来源跳过（测试），仍按格式脱敏。
func (s *Service) SetReadSecrets(chat ThreadSecretSource, vault VaultSource) {
	s.readChat, s.readVault = chat, vault
}

// readRedactor 返回 reader 读 targets 的内容时用的脱敏器；reader 不是 Space 协调者时为 nil（不脱敏）。按值脱敏覆盖
// targets 与 reader 自己引用的对话密钥（协调者转交给线程的密钥登记在它自己名下）、全部命名对话密钥，以及密钥库的全部
// 保密条目。命名密钥不按项目筛：Space 换过项目后，留下的线程仍含旧项目的值。这些值只用来遮盖，不登记给协调者。
// 没有目标线程的内容（new_thread 定时、项目、模型）不传 targets。
// 读库失败或任一条密钥解不开时返回错误，调用方不得把原文交给协调者。
func (s *Service) readRedactor(ctx context.Context, reader db.Thread, targets ...string) (*redact.Redactor, error) {
	if reader.Kind != threads.KindSpace {
		return nil, nil
	}
	red, failed, err := s.secretRedactor(ctx, append([]string{reader.ID}, targets...)...)
	if err != nil {
		return nil, redactUnavailable(failed, err)
	}
	return red, nil
}

// spaceRedactor 是看不出内容出自哪条线程时用的脱敏器：遮住 Space 协调者现在读得到的每条线程（含已归档的）自己的线程级
// 密钥，另加 extra 里的线程（已知的作者，可能已经移出范围；空串略去）。逐条线程取值，500 条约 7 ms，不要放在高频路径上。
func (s *Service) spaceRedactor(ctx context.Context, c toolCtx, extra ...string) (*redact.Redactor, error) {
	targets := slices.DeleteFunc(extra, func(id string) bool { return id == "" })
	for _, archived := range []bool{false, true} {
		list, err := s.listSpaceThreads(ctx, c.space, threads.ListFilter{Archived: &archived})
		if err != nil {
			return nil, redactUnavailable(c.ThreadID, err)
		}
		for _, t := range list {
			targets = append(targets, t.ID)
		}
	}
	return s.readRedactor(ctx, c.reader(), targets...)
}

// secretRedactor 是取值本身，不看读取方：threadIDs 引用的对话密钥、全部命名对话密钥与密钥库的全部保密条目。出错时 failed 是
// 取不到密钥的线程（与线程无关的来源记第一个），错误只来自读库与解密、不含值。
func (s *Service) secretRedactor(ctx context.Context, threadIDs ...string) (red *redact.Redactor, failed string, err error) {
	var vals []redact.Value
	if s.readChat != nil {
		sorted := slices.Sorted(slices.Values(threadIDs))
		for _, id := range slices.Compact(sorted) {
			cs, err := s.readChat.ThreadSecretsStrict(ctx, id)
			if err != nil {
				return nil, id, err
			}
			for _, c := range cs {
				vals = append(vals, redact.Value{ID: c.ID, Secret: c.Value})
			}
		}
		named, err := s.readChat.NamedStrict(ctx)
		if err != nil {
			return nil, threadIDs[0], err
		}
		for _, c := range named {
			vals = append(vals, redact.Value{ID: c.ID, Secret: c.Value})
		}
	}
	if s.readVault != nil {
		all, err := s.readVault.AllStrict(ctx)
		if err != nil {
			return nil, threadIDs[0], err
		}
		names := make([]string, 0, len(all))
		for n := range all {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			vals = append(vals, redact.Value{ID: n, Secret: all[n]})
		}
	}
	return redact.New(vals), "", nil
}

// errSecretUnreadable 是有密钥解不开时的错误：重试没有用，说明要找主人处理什么。
var errSecretUnreadable = errf(CodeCoordinatorUnavailable, "a secret stored in Oryn cannot be decrypted, so thread content cannot be checked for secrets and is withheld from Space coordinators. "+
	"Retrying will not help: tell the owner to re-enter or delete the unreadable secret (a chat secret, a vault secret or an SSH host password; the server log names it)")

// invalidThreadIDLog 在日志里代替格式不对的线程 id。
const invalidThreadIDLog = "(格式无效)"

// redactUnavailable 记下原因（错误只来自读库与解密，不含值），给调用方一个不带密钥名的错误。threadID 可能是模型给的
// 参数（误填的凭据），格式不对时不写进日志。
func redactUnavailable(threadID string, err error) error {
	if !ids.IsThread(threadID) {
		threadID = invalidThreadIDLog
	}
	slog.Warn("coord: 读取脱敏用的密钥失败，拒绝返回线程内容", "thread", threadID, "err", err)
	if errors.Is(err, secrets.ErrUnreadable) {
		return errSecretUnreadable
	}
	return errf(CodeCoordinatorUnavailable, "stored secrets could not be loaded, so thread content cannot be checked for secrets and is withheld; try again later")
}

// contentThreads 返回工具结果 v 里带有其内容的线程：线程内定时的目标、按线程分组的统计的各组、文件的来源线程。这些线程自己引用的对话
// 密钥也要遮住。
func contentThreads(v any) []string {
	var out []string
	switch t := v.(type) {
	case scheduleList:
		for _, sc := range t.Schedules {
			if sc.ThreadID != nil {
				out = append(out, *sc.ThreadID)
			}
		}
	case apigen.UsageStats:
		if string(t.GroupBy) == stats.GroupThread {
			for _, g := range t.Groups {
				out = append(out, g.Key)
			}
		}
	case spaceList:
		// 名称与目标可能带着那个 Space 的协调对话引用过的密钥
		for _, it := range t.Spaces {
			out = append(out, it.threadID)
		}
	case fileItem:
		if t.SourceThreadID != "" {
			out = append(out, t.SourceThreadID)
		}
	case fileList:
		for _, f := range t.Files {
			if f.SourceThreadID != "" {
				out = append(out, f.SourceThreadID)
			}
		}
	}
	return out
}

// redactToolError 给 Space 协调者的工具错误脱敏：错误可能带着调用方给的值或下层（建线程、投递、模型目录）的原文。取不到
// 密钥时只保留错误码与取不到的原因；写工具成功的结果不经过这里，不会被改成失败。
func (s *Service) redactToolError(ctx context.Context, c toolCtx, r threads.HostToolResult) threads.HostToolResult {
	if !r.IsError {
		return r
	}
	var a struct {
		ThreadID string       `json:"threadId"`
		Threads  []sendTarget `json:"threads"`
	}
	_ = json.Unmarshal(c.Args, &a) // 参数不合法时没有目标线程
	ids := []string{a.ThreadID}
	for _, t := range a.Threads {
		ids = append(ids, t.ThreadID)
	}
	red, err := s.readRedactor(ctx, c.reader(), ids...)
	if err != nil {
		withheld := failResult(err)
		if r.Text == withheld.Text {
			return r
		}
		code, _, _ := strings.Cut(r.Text, ":")
		return threads.HostToolResult{Text: code + ": the call failed, but the reason is withheld: " + errMessage(err), IsError: true}
	}
	r.Text = red.Text(r.Text)
	return r
}

// reader 是这次宿主工具调用的读取方（readRedactor 只用到 id 与种类）。
func (c toolCtx) reader() db.Thread { return db.Thread{ID: c.ThreadID, Kind: c.Kind} }
