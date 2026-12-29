package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// sender 是事件的发送者（载荷里的 sender）。
type sender struct{ Login, Type string }

func senderOf(p senderPayload) sender { return sender{Login: p.Login, Type: p.Type} }

// 驱动者档位（R13）。
const (
	driversWriters          = "writers"
	driversWritersAndAuthor = "writers_and_author"
	driversAnyone           = "anyone"
)

// writerAssociations 是直接视为写权限者的 author_association。
var writerAssociations = map[string]bool{"OWNER": true, "MEMBER": true, "COLLABORATOR": true}

type permKey struct {
	repoID int64
	login  string // 小写；空串表示「我的账号对该仓库有没有 push 权限」
}

type permEntry struct {
	ok  bool
	exp time.Time
}

// driveRule 是驱动判定用到的规则选项（R13）：档位、规则维护者、评审机器人（登录名都不区分大小写）。
type driveRule struct {
	drivers      string
	maintainers  []string
	reviewerBots []string
}

// defaultDriveRule 用于没有来源规则的线程（手动建的线程关联了 PR 等）：只认写权限者。
var defaultDriveRule = driveRule{drivers: driversWriters}

// ruleOf 取规则的驱动选项；列表列是 JSON 登录名数组，解析失败按空。
func ruleOf(t db.GithubTrigger) driveRule {
	r := driveRule{drivers: t.Drivers}
	_ = json.Unmarshal([]byte(t.Maintainers), &r.maintainers)
	_ = json.Unmarshal([]byte(t.ReviewerBots), &r.reviewerBots)
	if r.drivers == "" {
		r.drivers = driversWritersAndAuthor
	}
	return r
}

// botLogin 规范 bot 登录名：小写并去掉结尾的 `[bot]`（规则里写 `coderabbitai` 或 `coderabbitai[bot]` 都认）。
func botLogin(s string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), "[bot]")
}

func (r driveRule) isMaintainer(login string) bool {
	for _, m := range r.maintainers {
		if login != "" && strings.EqualFold(strings.TrimSpace(m), login) {
			return true
		}
	}
	return false
}

// isReviewerBot 报告 who 是不是规则的评审机器人：GitHub 说它是 Bot 账号，且登录名去掉 `[bot]` 后与列表项相同
// （人类账号不能靠与 bot 同名的登录名冒充）。
func (r driveRule) isReviewerBot(who sender) bool {
	if who.Login == "" || who.Type != "Bot" {
		return false
	}
	return slices.ContainsFunc(r.reviewerBots, func(b string) bool { return botLogin(b) == botLogin(who.Login) })
}

// pragmaAllowed 报告 login（这段文字的作者，assoc 是它的 author_association）的 `/model`、`/thinking` 指令是否生效（R14）：
// 只认 OWNER / MEMBER / COLLABORATOR 与规则维护者。
func (r driveRule) pragmaAllowed(login, assoc string) bool {
	return writerAssociations[strings.ToUpper(assoc)] || r.isMaintainer(login)
}

// drive 是驱动判定的结果：ok 为假时 reason 是拒绝原因；limit 是「任何人」档该发送者每小时的运行上限（0 = 不限）。
type drive struct {
	ok     bool
	reason string
	limit  int
	doubt  doubt // reason 为 reasonUnverified 时：为什么没查到
}

// canDrive 报告发送者 who 能否在仓库 repo（owner/name）上驱动 agent（R13）。author 是 issue / PR 的作者，assoc 是发送者
// 这条内容的 author_association（取不到时为空），r 是来源规则的选项。判定顺序：
//   - 规则的评审机器人放行（视为维护者指令）；其余 Bot 一律拒绝；
//   - 我的账号、规则维护者、assoc 为 OWNER / MEMBER / COLLABORATOR 放行；
//   - anyone 档放行其余所有人，但按人限流：CONTRIBUTOR 每小时 contributorMaxPerHour 次，其余 anyoneMaxPerHour 次；
//   - writers_and_author 档放行作者；
//   - 其余经 isWriter 查权限接口。
//
// err 非 nil 表示上游故障（可重试）。
func (s *Service) canDrive(ctx context.Context, repoID int64, who sender, author, assoc string, r driveRule) (drive, error) {
	if r.isReviewerBot(who) {
		return drive{ok: true}, nil
	}
	if who.Type == "Bot" {
		return drive{reason: "bot"}, nil
	}
	if who.Login == "" {
		return drive{reason: "no_write_access"}, nil
	}
	if mine, err := s.isUserLogin(ctx, who.Login); err != nil || mine {
		return drive{ok: mine}, err
	}
	if r.isMaintainer(who.Login) || writerAssociations[strings.ToUpper(assoc)] {
		return drive{ok: true}, nil
	}
	if r.drivers == driversAnyone {
		if strings.EqualFold(assoc, "CONTRIBUTOR") {
			return drive{ok: true, limit: contributorMaxPerHour}, nil
		}
		return drive{ok: true, limit: anyoneMaxPerHour}, nil
	}
	if r.drivers == driversWritersAndAuthor && author != "" && strings.EqualFold(author, who.Login) {
		return drive{ok: true}, nil
	}
	return s.writerDrive(ctx, repoID, who.Login)
}

// repoOwner 按编号取现在的仓库主人；读不到时不授予主人特权，临时故障交给投递重试。
func (s *Service) repoOwner(ctx context.Context, repoID int64, login string) (bool, error) {
	repo, err := s.repoByID(ctx, repoID)
	if err != nil {
		if retryable(err) {
			return false, err
		}
		return false, nil
	}
	owner, _, _ := strings.Cut(repo.FullName, "/")
	return login != "" && strings.EqualFold(owner, login), nil
}

// canLabel 只决定能否触发。事件名只能提示谁可能是仓库主人，不能证明身份。
func (s *Service) canLabel(ctx context.Context, repoID int64, repo string, who sender, r driveRule) (drive, error) {
	if who.Type == "Bot" {
		return drive{reason: "bot"}, nil
	}
	if who.Login == "" {
		return drive{reason: "no_write_access"}, nil
	}
	if mine, err := s.isUserLogin(ctx, who.Login); err != nil || mine {
		return drive{ok: mine}, err
	}
	if r.isMaintainer(who.Login) {
		return drive{ok: true}, nil
	}
	if owner, _, _ := strings.Cut(repo, "/"); strings.EqualFold(owner, who.Login) {
		if ok, err := s.repoOwner(ctx, repoID, who.Login); err != nil || ok {
			return drive{ok: ok}, err
		}
	}
	return s.writerDrive(ctx, repoID, who.Login)
}

// isUserLogin 报告 login 是不是「我的账号」；我的账号未连接时为否。
func (s *Service) isUserLogin(ctx context.Context, login string) (bool, error) {
	user, err := s.st.Q.GetGithubIdentity(ctx, slotUser)
	switch {
	case err == nil:
		return strings.EqualFold(user.Login, login), nil
	case isNoRows(err):
		return false, nil
	}
	return false, err
}

// reasonUnverified 是账号查不了权限或重试到上限仍没查到：不放行，但要告诉主人。
const reasonUnverified = "unverified"

// writerDrive 经 isWriter 判定；没有写权限时拒绝为 no_write_access，一直查不到时为 reasonUnverified。
func (s *Service) writerDrive(ctx context.Context, repoID int64, login string) (drive, error) {
	allowed, err := s.isWriter(ctx, repoID, login, false)
	switch {
	case errors.Is(err, errNoAnswer):
		return drive{reason: reasonUnverified, doubt: doubtOf(err)}, nil
	case err != nil && intakeReadFailed(err):
		return drive{}, err
	case err != nil && retryable(err) && (ctx.Value(lastTryKey{}) == nil || errKind(err) == kindRateLimited):
		return drive{}, fmt.Errorf("%w: %w", errUnverified, err)
	case err != nil:
		slog.Warn("github: 查询权限失败，不放行", "repo", repoID, "login", login, "err", err)
		return drive{reason: reasonUnverified, doubt: doubtOf(err)}, nil
	case !allowed:
		return drive{reason: "no_write_access"}, nil
	}
	return drive{ok: true}, nil
}

// errNoAnswer 是 GitHub 没法回答某人有没有写权限（我的账号没有 push 权限、未连接、读不到仓库等），重试也没用：不等于没有。
var (
	errNoAnswer = errors.New("GitHub cannot tell whether the user has write access")
	errReauth   = fmt.Errorf("%w: the owner's account is not connected or needs re-authorization", errNoAnswer)
	errNoPush   = fmt.Errorf("%w: the owner's account has no push access to the repository", errNoAnswer)
)

// isWriter 经 `collaborators/{login}/permission` 判定 login 对仓库是否有 write / admin 权限；(false, nil) 只表示 GitHub 明确
// 答了没有。该接口要求调用者有 push 权限（否则回 403，附录 B-9），所以先看我的账号的 permissions.push：为假时不调接口，回
// errNoPush；接口回 403 / 404 时回 errNoAnswer。两级结果都缓存 permTTL；fresh 为真时不用缓存里的「有写权限」（可能刚被收回），现查一次。
//
// 请求与缓存都按仓库 id，不按名字：仓库改名、转走之后，旧名字可能被别人拿去建了另一个仓库，按名字会查到那一个的权限。
func (s *Service) isWriter(ctx context.Context, repoID int64, login string, fresh bool) (bool, error) {
	push, err := s.canPush(ctx, repoID)
	if err != nil {
		return false, err
	}
	if !push {
		return false, errNoPush
	}
	return s.cachedPerm(permKey{repoID: repoID, login: strings.ToLower(login)}, fresh, func() (bool, error) {
		var out struct {
			Permission string `json:"permission"`
		}
		err := s.callAs(ctx, slotUser, http.MethodGet, repoIDPath(repoID)+"/collaborators/"+url.PathEscape(login)+"/permission", nil, &out)
		switch {
		case err == nil:
			s.accessRestored(repoID, doubtPerson)
			return out.Permission == "admin" || out.Permission == "write", nil
		case errKind(err) == kindRateLimited:
			return false, err
		case isStatus(err, http.StatusForbidden), isStatus(err, http.StatusNotFound):
			return false, errNoAnswer
		}
		return false, err
	})
}

// repoIDPath 是按 id 访问仓库的接口路径：不受改名、转移影响。
func repoIDPath(repoID int64) string { return "/repositories/" + strconv.FormatInt(repoID, 10) }

// canPush 报告我的账号对仓库有没有 push 权限（没有时查不了别人的权限）。
func (s *Service) canPush(ctx context.Context, repoID int64) (bool, error) {
	return s.cachedPerm(permKey{repoID: repoID}, false, func() (bool, error) {
		var r struct {
			Permissions struct {
				Push bool `json:"push"`
			} `json:"permissions"`
		}
		err := s.callAs(ctx, slotUser, http.MethodGet, repoIDPath(repoID), nil, &r)
		var ge *Error
		switch kind := errKind(err); {
		case err == nil:
			if r.Permissions.Push {
				s.accessRestored(repoID, doubtNoAccess)
			}
			return r.Permissions.Push, nil
		case kind == kindRateLimited: // 限流也回 403，不说明有没有权限
			return false, err
		case errors.As(err, &ge) && ge.Code == "github_identity_required": // 不缓存：重新授权后马上查得到
			return false, errReauth
		case kind == kindNotFound, kind == kindOrgRestricted, kind == kindSSORequired, isStatus(err, http.StatusForbidden):
			return false, nil
		}
		return false, err
	})
}

// cachedPerm 取 perms 缓存里未过期的结果（fresh 为真时不取其中为真的）；没有时调用 fetch，成功的结果缓存 permTTL（上游故障不缓存）。
func (s *Service) cachedPerm(key permKey, fresh bool, fetch func() (bool, error)) (bool, error) {
	s.mu.Lock()
	c, hit := s.perms[key]
	s.mu.Unlock()
	if hit && s.now().Before(c.exp) && !(fresh && c.ok) {
		return c.ok, nil
	}
	ok, err := fetch()
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	if s.perms == nil {
		s.perms = map[permKey]permEntry{}
	}
	s.perms[key] = permEntry{ok: ok, exp: s.now().Add(permTTL)}
	s.mu.Unlock()
	return ok, nil
}
