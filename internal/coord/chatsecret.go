package coord

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 对话密钥不经宿主工具转交。Core 执行宿主工具前把模型写的密钥别名还原成原值，控制面拿到的参数是明文；写进另一条线程的
// 消息、定时、资料或记录，就会落库、进搜索索引并交给那条线程的模型。这里一律拒绝，不换回 @s:<id>：引用只在特定前导字符后
// 才被解析（URL、拼接的值里不行），线程级密钥还得改绑到目标线程，等于扩大它能拿到的密钥。

// chatSecretText 是参数里带对话密钥的调用被拒绝时给模型的说明。
const chatSecretText = "nothing was done: the arguments contain a secret the owner protected in this conversation, and secrets cannot be passed on or stored through this tool. Leave the secret out and try again; if the other thread needs it, ask the owner to add it in that thread's own message box"

// chatSecretSummary 代替带对话密钥的 computer_* 调用的意图摘要。
const chatSecretSummary = "[arguments contain a protected secret; not recorded]"

// chatSecretGate 核对一次宿主工具调用的参数，返回可以落库的意图摘要。参数带着本对话引用过的对话密钥时返回 forbidden；
// computer_* 放行（在助手自己的电脑上使用密钥），但摘要不记参数。核对不了时不执行。
func (s *Service) chatSecretGate(ctx context.Context, c threads.HostToolCall) (string, error) {
	held, err := s.th.HoldsChatSecret(ctx, c.ThreadID, c.Args)
	switch {
	case err != nil:
		slog.Warn("coord: 核对宿主工具参数里的对话密钥失败，不执行", "thread", c.ThreadID, "tool", c.Name, "err", err)
		if errors.Is(err, secrets.ErrUnreadable) {
			return "", errf(CodeCoordinatorUnavailable, "nothing was done: a secret used in this conversation cannot be decrypted, so the arguments cannot be checked for it. "+
				"Retrying will not help: tell the owner to re-enter or delete the unreadable secret (the server log names it)")
		}
		return "", errf(CodeCoordinatorUnavailable, "the arguments could not be checked for protected secrets; nothing was done, try again")
	case !held:
		return string(c.Args), nil
	case strings.HasPrefix(c.Name, computerToolPrefix):
		return chatSecretSummary, nil
	}
	return "", errf(CodeForbidden, chatSecretText)
}
