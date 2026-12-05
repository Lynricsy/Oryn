package desktop

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// cleanName 校验 Profile 名字：trim 后 1–40 个字符，不含控制字符。
func cleanName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" || utf8.RuneCountInString(n) > maxNameRunes || !utf8.ValidString(n) || strings.IndexFunc(n, unicode.IsControl) >= 0 {
		return "", errf(http.StatusBadRequest, "invalid_request", "Profile 名字须为 1–40 个字符且不含控制字符")
	}
	return n, nil
}

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// getProfile 读取 Profile；不存在 → errNotFound。
func getProfile(ctx context.Context, q *db.Queries, id string) (db.BrowserProfile, error) {
	p, err := q.GetBrowserProfile(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errNotFound
	}
	return p, err
}

// view 把 Profile 行转换成 API 形态（holder 与 readers 带代表线程）。
// proxyNames / holders 可选：List 批量调用时预载代理名并复用已查过的 orb HolderView（PT1-12）。
func (s *Service) view(ctx context.Context, q *db.Queries, p db.BrowserProfile, readers []db.ListBrowserProfileReadersRow, proxyNames map[string]string, holders map[string]apigen.BrowserProfileHolder) (apigen.BrowserProfile, error) {
	v := apigen.BrowserProfile{
		ID: p.ID, Name: p.Name, Revision: p.Revision, SizeBytes: p.SizeBytes, SavedAt: p.SavedAt,
		SiteCount: p.SiteCount, AgentSelectable: p.AgentSelectable != 0, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
	if p.AvatarColor != nil {
		c := apigen.BrowserProfileAvatarColor(*p.AvatarColor)
		v.AvatarColor = &c
	}
	if p.SaveError != nil {
		e := apigen.BrowserProfileSaveError(*p.SaveError)
		v.SaveError = &e
	}
	if p.ProxyID != nil {
		v.ProxyID = p.ProxyID
		if proxyNames != nil {
			if name, ok := proxyNames[*p.ProxyID]; ok {
				v.ProxyName = &name
			}
		} else {
			bp, err := q.GetBrowserProxy(ctx, *p.ProxyID)
			switch {
			case err == nil:
				v.ProxyName = &bp.Name
			case !errors.Is(err, sql.ErrNoRows):
				return v, err
			}
		}
	}
	holderFor := func(orbID string, since int64) (apigen.BrowserProfileHolder, error) {
		if holders != nil {
			if h, ok := holders[orbID]; ok {
				h.Since = since
				return h, nil
			}
		}
		h, err := orbs.HolderView(ctx, q, orbID, since)
		if err != nil {
			return apigen.BrowserProfileHolder{}, err
		}
		if holders != nil {
			holders[orbID] = h
		}
		return h, nil
	}
	if p.HolderOrbID != nil {
		h, err := holderFor(*p.HolderOrbID, deref64(p.HeldAt))
		if err != nil {
			return v, err
		}
		v.Holder = &h
	}
	for _, r := range readers {
		if r.ProfileID == nil || *r.ProfileID != p.ID {
			continue
		}
		h, err := holderFor(r.OrbID, deref64(r.ReadonlyAt))
		if err != nil {
			return v, err
		}
		v.Readers = append(v.Readers, h)
	}
	return v, nil
}

// get 返回 Profile 的 API 形态。
func (s *Service) get(ctx context.Context, id string) (apigen.BrowserProfile, error) {
	q := s.st.Reader()
	p, err := getProfile(ctx, q, id)
	if err != nil {
		return apigen.BrowserProfile{}, err
	}
	readers, err := q.ListBrowserProfileReaders(ctx, &id)
	if err != nil {
		return apigen.BrowserProfile{}, err
	}
	return s.view(ctx, q, p, readers, nil, nil)
}

// List 按名字列出全部 Profile。
func (s *Service) List(ctx context.Context) ([]apigen.BrowserProfile, error) {
	q := s.st.Reader()
	rows, err := q.ListBrowserProfiles(ctx)
	if err != nil {
		return nil, err
	}
	readers, err := q.ListBrowserProfileReaders(ctx, nil)
	if err != nil {
		return nil, err
	}
	readersByProfile := make(map[string][]db.ListBrowserProfileReadersRow, len(readers))
	for _, r := range readers {
		if r.ProfileID != nil {
			readersByProfile[*r.ProfileID] = append(readersByProfile[*r.ProfileID], r)
		}
	}
	var proxyNames map[string]string
	for _, p := range rows {
		if p.ProxyID != nil {
			proxies, err := q.ListBrowserProxies(ctx)
			if err != nil {
				return nil, err
			}
			proxyNames = make(map[string]string, len(proxies))
			for _, bp := range proxies {
				proxyNames[bp.ID] = bp.Name
			}
			break
		}
	}
	holders := make(map[string]apigen.BrowserProfileHolder)
	out := make([]apigen.BrowserProfile, 0, len(rows))
	for _, p := range rows {
		v, err := s.view(ctx, q, p, readersByProfile[p.ID], proxyNames, holders)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// cleanColor 校验头像色：8 色之一；allowEmpty 时空串表示改回自动。
func cleanColor(c string, allowEmpty bool) error {
	if (allowEmpty && c == "") || apigen.BrowserProfileAvatarColor(c).Valid() {
		return nil
	}
	return errf(http.StatusBadRequest, "invalid_request", "头像色须为 red、orange、yellow、green、teal、blue、purple、pink 之一")
}

// Create 新建空 Profile（修订 0）。
func (s *Service) Create(ctx context.Context, req apigen.BrowserProfileCreate) (apigen.BrowserProfile, error) {
	n, err := cleanName(req.Name)
	if err != nil {
		return apigen.BrowserProfile{}, err
	}
	var color *string
	if req.AvatarColor != nil {
		if err := cleanColor(string(*req.AvatarColor), false); err != nil {
			return apigen.BrowserProfile{}, err
		}
		color = (*string)(req.AvatarColor)
	}
	id := ids.BrowserProfile()
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		cnt, err := q.CountBrowserProfiles(ctx)
		if err != nil {
			return err
		}
		if cnt >= maxProfiles {
			return errf(http.StatusConflict, "profile_limit", fmt.Sprintf("Profile 最多 %d 个", maxProfiles))
		}
		err = q.CreateBrowserProfile(ctx, db.CreateBrowserProfileParams{ID: id, Name: n, AvatarColor: color, Now: s.nowMs()})
		if isUnique(err) {
			return errf(http.StatusConflict, "profile_name_taken", "已有同名 Profile")
		}
		return err
	})
	if err != nil {
		return apigen.BrowserProfile{}, err
	}
	return s.get(ctx, id)
}

// Update 只改 patch 里出现的字段（名字、头像色、是否允许 orb 内 agent 选用、绑定的出口代理）；一个字段都没有 → invalid_request。
// proxyId 空串解除绑定；代理不存在 → 404 proxy_not_found。绑定的代理变了时通知 Config.ProfileProxyChanged（重新下发到
// 绑定这个 Profile 的 orb）。
func (s *Service) Update(ctx context.Context, id string, patch apigen.BrowserProfilePatch) (apigen.BrowserProfile, error) {
	if patch.Name == nil && patch.AvatarColor == nil && patch.AgentSelectable == nil && patch.ProxyID == nil {
		return apigen.BrowserProfile{}, errf(http.StatusBadRequest, "invalid_request", "至少要修改一个字段")
	}
	arg := db.UpdateBrowserProfileMetaParams{AvatarColor: patch.AvatarColor, ProxyID: patch.ProxyID, Now: s.nowMs(), ID: id}
	if patch.Name != nil {
		n, err := cleanName(*patch.Name)
		if err != nil {
			return apigen.BrowserProfile{}, err
		}
		arg.Name = &n
	}
	if patch.AvatarColor != nil {
		if err := cleanColor(*patch.AvatarColor, true); err != nil {
			return apigen.BrowserProfile{}, err
		}
	}
	if patch.AgentSelectable != nil {
		v := int64(0)
		if *patch.AgentSelectable {
			v = 1
		}
		arg.AgentSelectable = &v
	}
	var proxyChanged bool
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := getProfile(ctx, q, id)
		if err != nil {
			return err
		}
		if patch.ProxyID != nil {
			// 与删除代理（检查引用后删除）在同一把写锁下：不会绑到一个刚被删掉的代理
			if *patch.ProxyID != "" {
				if _, err := q.GetBrowserProxy(ctx, *patch.ProxyID); errors.Is(err, sql.ErrNoRows) {
					return errf(http.StatusNotFound, "proxy_not_found", "代理不存在")
				} else if err != nil {
					return err
				}
			}
			proxyChanged = strOr(cur.ProxyID, "") != *patch.ProxyID
		}
		_, err = q.UpdateBrowserProfileMeta(ctx, arg)
		if isUnique(err) {
			return errf(http.StatusConflict, "profile_name_taken", "已有同名 Profile")
		}
		return err
	})
	if err != nil {
		return apigen.BrowserProfile{}, err
	}
	if proxyChanged {
		slog.Info("浏览器 Profile 的出口代理已修改", "profile", id, "proxy", *patch.ProxyID)
		if s.cfg.ProfileProxyChanged != nil {
			s.cfg.ProfileProxyChanged(ctx, id)
		}
	}
	return s.get(ctx, id)
}

// Delete 删除 Profile：被独占持有 → profile_in_use；成功后清空引用它的项目默认值并删除归档目录。
// 只读使用者与没持有租约的独占绑定不阻止删除（绑定经外键置空），它们的有效出口随之可能改变（通知 BindingChanged）。
func (s *Service) Delete(ctx context.Context, id string) error {
	unlock, err := s.profLocks.lock(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	readers, err := s.st.Q.ListBrowserProfileReaders(ctx, &id)
	if err != nil {
		return err
	}
	bound, err := s.st.Q.ListOrbDesktopsByProfile(ctx, id)
	if err != nil {
		return err
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.DeleteBrowserProfile(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			p, err := getProfile(ctx, q, id)
			if err != nil {
				return err
			}
			return s.inUse(ctx, q, p)
		}
		return q.ClearProjectsBrowserProfile(ctx, id)
	})
	if err != nil {
		return err
	}
	if err := os.RemoveAll(s.profileDir(id)); err != nil {
		slog.Warn("删除 Profile 归档目录失败", "profile", id, "err", err)
	}
	slog.Info("浏览器 Profile 已删除", "profile", id)
	for _, r := range readers {
		s.o.RefreshDesktopScreen(ctx, r.OrbID, r.Screen)
	}
	for _, orbID := range bound {
		s.bindingChanged(ctx, orbID)
	}
	return nil
}

// inUse 返回 profile_in_use 错误，响应体为 ProfileInUseConflict（带持有者代表线程的标题与开始持有的时间）。
func (s *Service) inUse(ctx context.Context, q *db.Queries, p db.BrowserProfile) error {
	if p.HolderOrbID == nil {
		return errf(http.StatusConflict, "profile_in_use", "Profile 正在使用")
	}
	h, err := orbs.HolderView(ctx, q, *p.HolderOrbID, deref64(p.HeldAt))
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("Profile「%s」正在 orb %s 上使用", p.Name, h.OrbID)
	if h.ThreadTitle != nil {
		msg = fmt.Sprintf("Profile「%s」正在线程「%s」里使用", p.Name, strOr(h.ThreadTitle, *h.ThreadID))
	}
	return &Error{
		Code: "profile_in_use", Status: http.StatusConflict, Message: msg,
		Conflict: &apigen.ProfileInUseConflict{
			Code: apigen.ProfileInUseConflictCodeProfileInUse, Message: msg, ProfileID: p.ID, ProfileName: p.Name, Holder: h,
		},
	}
}

// normMode 规范化选用方式：空 = exclusive；非法 → invalid_request。
func normMode(mode apigen.BrowserProfileMode) (apigen.BrowserProfileMode, error) {
	if mode == "" {
		return apigen.BrowserProfileModeExclusive, nil
	}
	if !mode.Valid() {
		return "", errf(http.StatusBadRequest, "invalid_request", "profileMode 须为 exclusive / readonly / takeover")
	}
	return mode, nil
}

// ResolveForNewOrb 决定新 orb 选用的 Profile：explicit == nil → 项目的默认 Profile（没有项目或没设为空）；
// *explicit == "" → 不用；否则须存在（profile_not_found）。以 exclusive 选用而 Profile 正被某台 orb 独占持有 → profile_in_use。
func (s *Service) ResolveForNewOrb(ctx context.Context, explicit *string, projectID string, mode apigen.BrowserProfileMode) (string, error) {
	mode, err := normMode(mode)
	if err != nil {
		return "", err
	}
	var id string
	switch {
	case explicit == nil:
		if projectID == "" {
			return "", nil
		}
		prj, err := s.st.Q.GetProject(ctx, projectID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if prj.DefaultBrowserProfileID == nil || *prj.DefaultBrowserProfileID == "" {
			return "", nil
		}
		id = *prj.DefaultBrowserProfileID
	case *explicit == "":
		return "", nil
	default:
		id = *explicit
	}
	p, err := getProfile(ctx, s.st.Q, id)
	if err != nil {
		if errors.Is(err, errNotFound) && explicit == nil {
			slog.Warn("项目的默认浏览器 Profile 已不存在，按不用处理", "project", projectID, "profile", id)
			return "", nil
		}
		return "", err
	}
	if mode == apigen.BrowserProfileModeExclusive && p.HolderOrbID != nil {
		return "", s.inUse(ctx, s.st.Q, p)
	}
	return id, nil
}

// CheckExists 校验 Profile 存在（项目默认值写入前）；不存在 → profile_not_found。
func (s *Service) CheckExists(ctx context.Context, id string) error {
	_, err := getProfile(ctx, s.st.Q, id)
	return err
}
