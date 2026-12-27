package notify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/glyph"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// avatarResolver 批量解析通知头像，避免 List() 对同一个 Bot 的身份与同一线程重复查库。
type avatarResolver struct {
	s *Service
	// bots 是 Bot id → 已解析的头像（"" = 主 Bot）。
	bots    map[string]*apigen.NotificationAvatar
	threads map[string]*db.Thread
}

func (s *Service) newAvatarResolver() *avatarResolver {
	return &avatarResolver{s: s, bots: map[string]*apigen.NotificationAvatar{}, threads: map[string]*db.Thread{}}
}

// resolve 返回一条通知的发送者头像元数据：
//   - Bot 的主线（动态）与全局助手对话线程（kind == "assistant"）→ 对话所属 Bot 的头像（M44）；
//     /settings/assistant 系统通知 → 主 Bot 的头像；
//   - 房间通知（link 为 /assistant/rooms/<id>，M46）→ bot_id 记的首个发言 Bot 的头像；
//   - 其它普通线程 → 线程标题卡图标 + 线程色；
//   - 无线程系统通知 → system 默认。
func (r *avatarResolver) resolve(ctx context.Context, n db.Notification) *apigen.NotificationAvatar {
	threadID, link, title := n.ThreadID, n.Link, n.Title
	if threadID != nil && *threadID != "" {
		th := r.thread(ctx, *threadID)
		if th != nil && th.Kind == "assistant" {
			botID := ""
			if th.BotID != nil {
				botID = *th.BotID
			}
			return r.assistantAvatar(ctx, botID)
		}
		rawTitle := title
		var color *string
		if th != nil {
			if th.Title != "" {
				rawTitle = th.Title
			}
			color = th.Color
		}
		av := ThreadAvatar(rawTitle, color)
		return &av
	}
	if link != nil {
		if _, ok := roomOf(*link); ok {
			if n.BotID != nil && *n.BotID != "" {
				return r.assistantAvatar(ctx, *n.BotID)
			}
			return &apigen.NotificationAvatar{Kind: apigen.NotificationAvatarKindSystem}
		}
		if isAssistantPath(*link) {
			return r.assistantAvatar(ctx, "")
		}
	}
	return &apigen.NotificationAvatar{Kind: apigen.NotificationAvatarKindSystem}
}

// isAssistantPath 报告无线程通知的落点是否在助手页下（含 /assistant/rooms/…；房间通知在 resolve 里先按房间分支处理）。
func isAssistantPath(link string) bool {
	return link == "/settings/assistant" || strings.HasPrefix(link, "/settings/assistant/") ||
		link == "/assistant" || strings.HasPrefix(link, "/assistant/")
}

// path 返回通知的站内落点（见 notificationPath），线程行与头像共用一份缓存。
func (r *avatarResolver) path(ctx context.Context, threadID, link *string) string {
	if threadID != nil && *threadID != "" {
		return threadPath(r.thread(ctx, *threadID), *threadID)
	}
	return linkPath(link)
}

// threadPath 是线程通知的站内落点（M44）：专职 Bot 的主线为 /assistant/b/<botId>，它的其它助手对话为 /assistant/<id>；
// 主 Bot 与其它线程保持 /t/<id>（Web 把助手对话重定向到助手页）。th 为 nil（读不到线程）按普通线程。
func threadPath(th *db.Thread, id string) string {
	if th != nil && th.Kind == "assistant" && th.BotID != nil && *th.BotID != bots.PrimaryID {
		if th.Main == 1 {
			return "/assistant/b/" + *th.BotID
		}
		return "/assistant/" + id
	}
	return "/t/" + id
}

func (r *avatarResolver) thread(ctx context.Context, id string) *db.Thread {
	if th, ok := r.threads[id]; ok {
		return th
	}
	row, err := r.s.st.Q.GetThread(ctx, id)
	if err != nil {
		r.threads[id] = nil
		return nil
	}
	r.threads[id] = &row
	return &row
}

// assistantAvatar 读取 Bot（botID 空 = 主 Bot，M41/M44）自己的头像设置（不跟随默认 Agent 身份，与客户端 AssistantMark 一致）：
// 自定义图片只下发 8 位摘要 hash，由移动端按需拉取并缓存；自定义字形直接随载荷下发并附 hash；
// 主 Bot 没设过时是缺省角色的静态小头像；专职 Bot 没设过时 icon 与 hash 皆空，客户端显示默认 sparkle 标记。
func (r *avatarResolver) assistantAvatar(ctx context.Context, botID string) *apigen.NotificationAvatar {
	av, ok := r.bots[botID]
	if !ok {
		var b db.Bot
		var err error
		if botID != "" {
			b, err = r.s.st.Q.GetBot(ctx, botID)
		} else {
			b, err = r.s.st.Q.GetPrimaryBot(ctx)
		}
		a := apigen.NotificationAvatar{Kind: apigen.NotificationAvatarKindAssistant}
		if err == nil {
			a = BotAvatar(b)
		}
		av = &a
		r.bots[botID] = av
	}
	cp := *av
	return &cp
}

// ThreadAvatar 是普通线程（含 Space 的协调对话）的头像元数据：标题卡图标 + 线程色。rawTitle 是带标题卡前缀的原始标题。
// 通知与分享进来的落点列表（M52）共用。
func ThreadAvatar(rawTitle string, color *string) apigen.NotificationAvatar {
	av := apigen.NotificationAvatar{Kind: apigen.NotificationAvatarKindThread}
	if card, ok := glyph.ParseTitleCard(rawTitle); ok && card.Icon != "" {
		av.Icon = new(card.Icon)
	}
	if color != nil && *color != "" {
		av.Color = new(*color)
	}
	return av
}

// BotAvatar 是 Bot 自己的头像元数据（kind = assistant）。通知与分享进来的落点列表（M52）共用。
func BotAvatar(b db.Bot) apigen.NotificationAvatar {
	b = bots.WithDefaultAvatar(b)
	av := apigen.NotificationAvatar{Kind: apigen.NotificationAvatarKindAssistant}
	switch {
	case b.AvatarImage != nil && *b.AvatarImage != "":
		av.Hash = new(avatarDigest("image", *b.AvatarImage))
	case b.AvatarIcon != nil && *b.AvatarIcon != "":
		av.Icon = new(*b.AvatarIcon)
		av.Hash = new(avatarDigest("icon", *b.AvatarIcon))
	}
	return av
}

func avatarDigest(kind, val string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(kind))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(val))
	return hex.EncodeToString(h.Sum(nil))[:8]
}
