package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// doubt 是一个人的写权限为什么没查到；零值是查清楚了。
type doubt int

// 数值随回流行落库（outboxItem.Doubt），只能往后加。
const (
	doubtNone      doubt = iota
	doubtTemporary       // 暂时出错，过一会儿可能就查得到
	doubtReauth          // 我的账号授权失效，重新授权之前都查不了
	doubtNoAccess        // 我的账号对仓库没有 push 权限等，查不了这个仓库的任何人
	doubtPerson          // GitHub 答不了这个人
)

// doubtOf 把 isWriter 的错误归到 doubt。
func doubtOf(err error) doubt {
	var ge *Error
	switch {
	case err == nil:
		return doubtNone
	case errors.Is(err, errReauth), isStatus(err, http.StatusUnauthorized), errors.As(err, &ge) && ge.NotConnected():
		return doubtReauth
	case errors.Is(err, errNoPush):
		return doubtNoAccess
	case errors.Is(err, errNoAnswer):
		return doubtPerson
	}
	return doubtTemporary
}

// heldItem 是没送进线程的一条；doubt 为零值是确认作者没有写权限。
type heldItem struct {
	outboxItem
	doubt doubt
}

// standingKey 标识一种长期不变的原因，同一个只说一次。
type standingKey struct {
	threadID string
	doubt    doubt
	about    string // 确认没有写权限按登录名；授权失效按授权时刻；无 push 或权限接口拒答按仓库
}

// noticeBudget 是一个线程「暂时出错」的通知在这一小时里的用量；over 是超出后还没说的，按 owner/repo#n。
type noticeBudget struct {
	since time.Time
	sent  int
	over  map[string]*heldCount
}

type heldCount struct {
	n      int
	actors []string
}

// 通知里引用没送到的内容：每条通知引用几条、每条开头多少字（三行放得下）；maxHeldNoticesPerHour 是一个线程每小时至多逐条说几次。
const (
	quotedPerNotice       = 2
	maxQuotedRunes        = 16
	maxHeldNoticesPerHour = 4
)

// withheld 告诉主人哪些内容没送进线程：
//   - 确认没有写权限：每个人在一个线程里说一次，并说明之后的也不送；
//   - 我的账号一直查不了（授权失效、没有 push 权限、权限接口拒答）：每个线程说一次，恢复后再失效再说；
//   - 暂时出错：可能是自己人的话，逐条说；每个线程每小时至多 maxHeldNoticesPerHour 条通知，其余由 tellHeldOver 合成一条。
//
// 用量与说过没有只在内存里，重启后重新计。
func (s *Service) withheld(ctx context.Context, threadID string, repoID int64, repo string, number int64, held []heldItem) {
	if s.n == nil {
		return
	}
	at := fmt.Sprintf("%s#%d", repo, number)
	var temporary []outboxItem
	var order []standingKey
	standing := map[standingKey][]outboxItem{}
	for _, h := range held {
		k := standingKey{threadID: threadID, doubt: h.doubt}
		switch h.doubt {
		case doubtTemporary:
			temporary = append(temporary, h.outboxItem)
			continue
		case doubtReauth:
			if id, err := s.st.Q.GetGithubIdentity(ctx, slotUser); err == nil {
				k.about = fmt.Sprint(id.ConnectedAt)
			}
		case doubtNoAccess, doubtPerson:
			k.about = strconv.FormatInt(repoID, 10)
		default:
			k.about = strings.ToLower(h.Actor)
		}
		if _, ok := standing[k]; !ok {
			order = append(order, k)
		}
		standing[k] = append(standing[k], h.outboxItem)
	}
	for _, k := range order {
		s.mu.Lock()
		told := s.standingTold[k]
		if s.standingTold == nil {
			s.standingTold = map[standingKey]bool{}
		}
		s.standingTold[k] = true
		s.mu.Unlock()
		if told {
			continue
		}
		zh, en := "没有写权限，线程有密钥，之后也不送。在线程里说，或归档后重触发。",
			"The author has no write access and this thread can use your credentials, so later ones are held too. Tell the thread directly, or archive it and trigger again."
		switch k.doubt {
		case doubtReauth:
			zh, en = "查不了写权限，之后也不送。请重新连接「我的账号」，或把信任的人加进规则的「维护者」。",
				"Write access cannot be checked, so later ones are held too. Reconnect your GitHub account or add trusted authors to the trigger's maintainers."
		case doubtNoAccess, doubtPerson:
			zh, en = "查不了写权限，之后也不送。是自己人就加进规则的「维护者」。",
				"Write access cannot be checked, so later ones are held too. If you trust the author, add them to the trigger's maintainers."
		}
		s.postHeld(ctx, threadID, at, standing[k], zh, en)
	}
	for group := range slices.Chunk(temporary, quotedPerNotice) {
		if s.spendHeldNotice(threadID, at, group) {
			s.postHeld(ctx, threadID, at, group, "没查到有没有写权限，请直接在线程里说。",
				"Could not confirm the author's write access. To act on it, tell the thread directly.")
		}
	}
}

// postHeld 发一条「没送进来」的通知，引用开头几条。
func (s *Service) postHeld(ctx context.Context, threadID, at string, items []outboxItem, zh, en string) {
	quotedZH, quotedEN := quoteItems(items)
	s.postThreadError(ctx, threadID, s.st.OwnerText(ctx,
		fmt.Sprintf("%s 有 %d 条没送进来：%s。%s", at, len(items), quotedZH, zh),
		fmt.Sprintf("%d item(s) on %s not delivered: %s. %s", len(items), at, quotedEN, en)))
}

func (s *Service) postThreadError(ctx context.Context, threadID, body string) {
	if err := s.n.PostThread(ctx, threadID, "error", body); err != nil {
		slog.Warn("github: 发送内容未送达通知失败", "thread", threadID, "err", err)
	}
}

// spendHeldNotice 报告线程这一小时还能不能再逐条说一次；不能时把这几条记进待合并的总数。
func (s *Service) spendHeldNotice(threadID, at string, items []outboxItem) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.heldNotices[threadID]
	if b == nil {
		if s.heldNotices == nil {
			s.heldNotices = map[string]*noticeBudget{}
		}
		b = &noticeBudget{since: s.now()}
		s.heldNotices[threadID] = b
	}
	if b.sent < maxHeldNoticesPerHour {
		b.sent++
		return true
	}
	if b.over == nil {
		b.over = map[string]*heldCount{}
	}
	c := b.over[at]
	if c == nil {
		c = &heldCount{}
		b.over[at] = c
	}
	c.n += len(items)
	for _, it := range items {
		if len(c.actors) <= quotedPerNotice && !slices.Contains(c.actors, "@"+it.Actor) {
			c.actors = append(c.actors, "@"+it.Actor)
		}
	}
	return false
}

// tellHeldOver 在一小时的用量到期时把超出的合成一条，写总数与是谁；all 为真（停机）时不等到期。
func (s *Service) tellHeldOver(ctx context.Context, all bool) {
	now := s.now()
	type due struct {
		threadID, at string
		heldCount
	}
	var out []due
	s.mu.Lock()
	for id, b := range s.heldNotices {
		if !all && now.Sub(b.since) < time.Hour {
			continue
		}
		if len(b.over) == 0 {
			delete(s.heldNotices, id)
			continue
		}
		for at, c := range b.over {
			out = append(out, due{id, at, *c})
		}
		*b = noticeBudget{since: now, sent: 1}
	}
	s.mu.Unlock()
	for _, d := range out {
		who := strings.Join(d.actors[:min(len(d.actors), quotedPerNotice)], ", ")
		if len(d.actors) > quotedPerNotice {
			who += ", …"
		}
		s.postThreadError(ctx, d.threadID, s.st.OwnerText(ctx,
			fmt.Sprintf("%s 另有 %d 条没送进来（%s）。没查到有没有写权限，请到 GitHub 上看。", d.at, d.n, strings.ReplaceAll(who, ", ", "、")),
			fmt.Sprintf("%d more item(s) on %s not delivered (%s). Could not confirm the author's write access; see them on GitHub.", d.n, d.at, who)))
	}
}

// 仓库可读不代表权限接口可读；只有对应接口恢复，才允许下次故障再提醒。
func (s *Service) accessRestored(repoID int64, cause doubt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.standingTold {
		if k.doubt == doubtReauth || k.doubt == cause && k.about == strconv.FormatInt(repoID, 10) {
			delete(s.standingTold, k)
		}
	}
}

// tellDelayed 同一线程可能关联多个 PR；仍在等读库恢复的键共用一次提醒。发通知时不持有 outboxMu。
func (s *Service) tellDelayed(ctx context.Context, k outboxKey, repo string, rows []db.GithubOutbox) {
	if s.n == nil {
		return
	}
	s.outboxMu.Lock()
	b := s.outboxRetry[k]
	if b.readNotified {
		s.outboxMu.Unlock()
		return
	}
	told := false
	for key, other := range s.outboxRetry {
		if key.threadID == k.threadID && other.readNotified {
			told = true
			break
		}
	}
	b.readNotified = true
	s.outboxRetry[k] = b
	s.outboxMu.Unlock()
	if told {
		return
	}
	items := make([]outboxItem, min(len(rows), quotedPerNotice))
	for i := range items {
		_ = json.Unmarshal([]byte(rows[i].Item), &items[i])
	}
	zh, en := quoteItems(items)
	body := s.st.OwnerText(ctx,
		fmt.Sprintf("%s#%d 有 %d 条还没送到：%s。暂时读不到本地数据，会继续重试。急事请到 GitHub 查看。", repo, k.number, len(rows), zh),
		fmt.Sprintf("%d item(s) on %s#%d delayed: %s. Local data is unavailable. We'll keep retrying. Check GitHub for urgent updates.", len(rows), repo, k.number, en))
	if err := s.n.PostThread(ctx, k.threadID, "error", body); err != nil {
		slog.Warn("github: 发送回流延迟通知失败", "thread", k.threadID, "err", err)
		s.outboxMu.Lock()
		b.readNotified = false
		s.outboxRetry[k] = b
		s.outboxMu.Unlock()
	}
}

// tellExpired 告诉主人哪些评论一直没送进线程、不再重试；每条都写出来，多的分几条通知。
func (s *Service) tellExpired(ctx context.Context, k outboxKey, repo string, rows []db.GithubOutbox) {
	items := make([]outboxItem, len(rows))
	for i, r := range rows {
		_ = json.Unmarshal([]byte(r.Item), &items[i])
	}
	for group := range slices.Chunk(items, quotedPerNotice) {
		zh, en := quoteItems(group)
		s.postThreadError(ctx, k.threadID, s.st.OwnerText(ctx,
			fmt.Sprintf("%s#%d 有 %d 条超过一天没能送进来，不再重试：%s。要处理就直接在线程里说。", repo, k.number, len(group), zh),
			fmt.Sprintf("%d item(s) on %s#%d could not be delivered for over a day and will not be retried: %s. To act on them, tell the thread directly.", len(group), repo, k.number, en)))
	}
}

// innerQuotes 把正文里的「」换成『』：不能借引号冒充另一个人的话。
var innerQuotes = strings.NewReplacer("「", "『", "」", "』")

// quoteItems 列出开头几条是谁写的、说了什么，中英文各一份；中文里同一个人连着几条只写一次名字。
func quoteItems(items []outboxItem) (zh, en string) {
	var zhs, ens []string
	last := ""
	for _, it := range items[:min(len(items), quotedPerNotice)] {
		who, body := "@"+it.Actor, singleLine(it.Body)
		if short := clip(body, maxQuotedRunes); short != body {
			body = short + "…"
		}
		z, e := who, who
		if body != "" {
			e += fmt.Sprintf(": %q", body)
			if z = "「" + innerQuotes.Replace(body) + "」"; who != last {
				z = who + z
			}
		}
		zhs, ens, last = append(zhs, z), append(ens, e), who
	}
	if len(items) > quotedPerNotice {
		zhs, ens = append(zhs, "…"), append(ens, "…")
	}
	return strings.Join(zhs, "；"), strings.Join(ens, "; ")
}
