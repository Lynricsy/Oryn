package coord

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// Space 协调者读到的线程内容先脱敏（M56）。Core 只把 @s: 密钥遮成别名，env 密钥、按格式可认的凭据与主人用 `!` 跑的
// 命令在库里都是明文，所以控制面自己遮。顺序固定：取原文 → 脱敏 → 截断 / 分页 → wrapUntrusted。

// ThreadSecretSource 给出线程引用的对话密钥（*secrets.ChatSecrets 实现）。任一条解不开必须返回错误，不能跳过：
// 少一个值就会把它的明文交给协调者。
type ThreadSecretSource interface {
	ThreadSecretsStrict(ctx context.Context, threadID string) ([]secrets.ChatValue, error)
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
// targets 与 reader 自己引用的对话密钥（协调者转交给线程的密钥登记在它自己名下）以及密钥库的全部保密条目。
// 读库失败或任一条密钥解不开时返回错误，调用方不得把原文交给协调者。
func (s *Service) readRedactor(ctx context.Context, reader db.Thread, targets ...string) (*redact.Redactor, error) {
	if reader.Kind != threads.KindSpace {
		return nil, nil
	}
	var vals []redact.Value
	if s.readChat != nil {
		ids := append([]string{reader.ID}, targets...)
		slices.Sort(ids)
		for _, id := range slices.Compact(ids) {
			cs, err := s.readChat.ThreadSecretsStrict(ctx, id)
			if err != nil {
				return nil, redactUnavailable(id, err)
			}
			for _, c := range cs {
				vals = append(vals, redact.Value{ID: c.ID, Secret: c.Value})
			}
		}
	}
	if s.readVault != nil {
		all, err := s.readVault.AllStrict(ctx)
		if err != nil {
			return nil, redactUnavailable(reader.ID, err)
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
	return redact.New(vals), nil
}

// errSecretUnreadable 是有密钥解不开时的错误：重试没有用，说明要找主人处理什么。
var errSecretUnreadable = errf(CodeCoordinatorUnavailable, "a secret stored in Oryn cannot be decrypted, so thread content cannot be checked for secrets and is withheld from Space coordinators. "+
	"Retrying will not help: tell the owner to re-enter or delete the unreadable secret (a chat secret, a vault secret or an SSH host password; the server log names it)")

// redactUnavailable 记下原因（错误只来自读库与解密，不含值），给调用方一个不带密钥名的错误。
func redactUnavailable(threadID string, err error) error {
	slog.Warn("coord: 读取脱敏用的密钥失败，拒绝返回线程内容", "thread", threadID, "err", err)
	if errors.Is(err, secrets.ErrUnreadable) {
		return errSecretUnreadable
	}
	return errf(CodeCoordinatorUnavailable, "stored secrets could not be loaded, so thread content cannot be checked for secrets and is withheld; try again later")
}

// reader 是这次宿主工具调用的读取方（readRedactor 只用到 id 与种类）。
func (c toolCtx) reader() db.Thread { return db.Thread{ID: c.ThreadID, Kind: c.Kind} }
