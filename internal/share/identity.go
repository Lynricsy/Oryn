package share

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 分享页的身份（M9.6）：全局 agent 的名字与头像，加上这段对话里用到且设了头像的 role。
// 公开条目里的来源记录只带每个分享各不相同的不透明键（roleKeys），role id、名字、头像只经 PublicIdentity 出网，
// 且只含用到的 role；没用到的 role 在匿名面上至多以不透明键出现。本文件是身份在匿名面上的唯一出口。

// roleKeys 生成 role 在某个分享里的不透明键：hex(HMAC-SHA256(secret, shareID + "\x00" + role)) 的前 16 位。
// secret 只在服务端（Config.RoleKeySecret）：shareID 会出现在所有者 API 与日志里，且其时间戳部分可由 sharedAt 推出，
// 不加密钥时拿到 shareID 就能用 role 名字典反推出全部键（含点过却没用的 role）。有密钥后键既不能反推，也不能跨分享关联。
type roleKeys struct {
	secret  []byte
	shareID string
}

func (k roleKeys) of(role string) string {
	m := hmac.New(sha256.New, k.secret)
	m.Write([]byte(k.shareID + "\x00" + role))
	return hex.EncodeToString(m.Sum(nil))[:16]
}

// roleKeys 返回某个分享的键生成器。
func (s *Service) roleKeys(shareID string) roleKeys {
	return roleKeys{secret: s.cfg.RoleKeySecret, shareID: shareID}
}

// publicModelSourceData 是公开面上来源记录的 data：只留白名单字段，role / alias 换成不透明键。
type publicModelSourceData struct {
	V      int    `json:"v"`
	Source string `json:"source"`
	Model  string `json:"model"`
	Role   string `json:"role,omitempty"`
	Alias  string `json:"alias,omitempty"`
}

// publicReservedRoles 是 model_change.role 里由 omp 自己写的保留值：公开面原样保留（客户端靠它们识别回退 / 临时切换），
// 其余都是用户配置的 role 名，换成本分享的不透明键。
var publicReservedRoles = map[string]bool{"default": true, "fallback": true, "prewalk": true, "temporary": true}

// publicEntry 返回条目在某个分享公开面上的视图：主会话文件里的来源记录换成清洗形状
// `{"type":"custom","customType":"oryn-model-source","data":{v, source, model, role?, alias?}}`（role / alias 为不透明键，
// 其余字段丢弃）；model_change 的 role 不是保留值时换成不透明键（否则点过却没用的 role 名会出现在公开条目里）；
// 换人查退回去的话换成那遍检查的意见（checks.go，who 查是谁做的）；其余条目交给 transcript.Public（其它 custom 条目仍被清空）。
func publicEntry(keys roleKeys, who func(id string) checker, e transcript.Entry) (transcript.Entry, bool) {
	if !transcript.IsMainFile(e.File) {
		return transcript.Entry{}, false
	}
	if c, ok := publicCheck(keys, who, e); ok {
		return c, true
	}
	if e.Type == "model_change" {
		return publicModelChange(keys, e)
	}
	ms, ok := transcript.ParseModelSource(e)
	if !ok {
		return transcript.Public(e)
	}
	d := publicModelSourceData{V: 1, Source: ms.Source, Model: ms.Model}
	if ms.Role != "" {
		d.Role = keys.of(ms.Role)
	}
	if ms.Alias != "" {
		d.Alias = keys.of(ms.Alias)
	}
	b, err := json.Marshal(struct {
		Type       string                `json:"type"`
		CustomType string                `json:"customType"`
		Data       publicModelSourceData `json:"data"`
	}{"custom", transcript.ModelSourceType, d})
	if err != nil {
		return transcript.Public(e)
	}
	e.Payload = b
	return e, true
}

// publicModelChange 把 model_change 的 role（非保留值）换成不透明键，其余字段原样保留；载荷解析失败时只留类型。
func publicModelChange(keys roleKeys, e transcript.Entry) (transcript.Entry, bool) {
	var p map[string]json.RawMessage
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		e.Payload = []byte(`{"type":"model_change"}`)
		return e, true
	}
	if raw, ok := p["role"]; ok {
		var role string
		if json.Unmarshal(raw, &role) != nil {
			delete(p, "role")
		} else if !publicReservedRoles[role] {
			b, _ := json.Marshal(keys.of(role))
			p["role"] = b
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		e.Payload = []byte(`{"type":"model_change"}`)
		return e, true
	}
	e.Payload = b
	return e, true
}

// nonEmpty 把空串 / nil 统一成 nil。
func nonEmpty(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	return p
}

// buildIdentity 按范围现算身份：全局 agent 身份（名字与头像都没设则省略），以及范围内活动分支上「生效期间出现过
// message 条目」的 role / startup 来源记录与退回过意见的检查者各自取候选 [role, alias] 里第一个设了头像的 role（按 role 去重、按首次用到排序）。
func (s *Service) buildIdentity(ctx context.Context, sc *scope) (apigen.PublicShareIdentity, error) {
	out := apigen.PublicShareIdentity{Roles: []apigen.PublicRoleIdentity{}}
	ag, err := s.st.Q.GetOwnerAgentIdentity(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if a := (apigen.AgentIdentity{Name: nonEmpty(ag.AgentName), AvatarIcon: nonEmpty(ag.AgentAvatarIcon), AvatarImage: nonEmpty(ag.AgentAvatarImage)}); a.Name != nil || a.AvatarIcon != nil || a.AvatarImage != nil {
		out.Agent = &a
	}
	if out.User, err = s.userFace(ctx); err != nil {
		return out, err
	}

	links, err := s.st.Q.ListMainEntryLinks(ctx, db.ListMainEntryLinksParams{ThreadID: sc.thread.ID, UntilSeq: sc.until})
	if err != nil {
		return out, err
	}
	types := make(map[int64]string, len(links))
	for _, l := range links {
		if sc.on(l.Seq) {
			types[l.Seq] = l.Type
		}
	}
	srcs, err := s.st.Q.ListModelSourceEntries(ctx, db.ListModelSourceEntriesParams{ThreadID: sc.thread.ID, UntilSeq: sc.until})
	if err != nil {
		return out, err
	}
	payloads := make(map[int64][]byte, len(srcs))
	for _, r := range srcs {
		payloads[r.Seq] = r.Payload
	}
	branch := make([]transcript.Entry, 0, len(sc.branch))
	for _, seq := range sc.branch {
		if typ, ok := types[seq]; ok {
			branch = append(branch, transcript.Entry{Seq: seq, Type: typ, Payload: payloads[seq]})
		}
	}
	if err := s.addAgentIdentities(ctx, sc, &out); err != nil {
		return out, err
	}
	used := transcript.UsedRoles(branch)
	backs, err := s.st.Q.ListCheckBackEntries(ctx, db.ListCheckBackEntriesParams{ThreadID: sc.thread.ID, UntilSeq: sc.until})
	if err != nil {
		return out, err
	}
	for _, r := range backs {
		if !sc.on(r.Seq) {
			continue
		}
		if id, _, ok := checkBack(r.Payload); ok {
			if by := s.checkerOf(id); by.role != "" {
				used = append(used, []string{by.role, cmp.Or(by.alias, by.role)})
			}
		}
	}
	if len(used) == 0 {
		return out, nil
	}

	var names map[string]string
	if s.cfg.RoleNames != nil {
		names = s.cfg.RoleNames()
	}
	avatars := map[string]*db.GetRoleAvatarRow{} // role → 头像行（nil = 没设）
	avatar := func(role string) (*db.GetRoleAvatarRow, error) {
		if a, ok := avatars[role]; ok {
			return a, nil
		}
		row, err := s.st.Q.GetRoleAvatar(ctx, role)
		var a *db.GetRoleAvatarRow
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return nil, err
		case nonEmpty(row.AvatarIcon) != nil || nonEmpty(row.AvatarImage) != nil:
			a = &row
		}
		avatars[role] = a
		return a, nil
	}
	added := map[string]bool{}
	for _, cands := range used {
		for _, role := range cands {
			a, err := avatar(role)
			if err != nil {
				return out, err
			}
			if a == nil {
				continue
			}
			if !added[role] {
				added[role] = true
				ri := apigen.PublicRoleIdentity{Key: sc.keys.of(role), Role: role, AvatarIcon: nonEmpty(a.AvatarIcon), AvatarImage: nonEmpty(a.AvatarImage)}
				if n := names[role]; n != "" {
					ri.Name = &n
				}
				out.Roles = append(out.Roles, ri)
			}
			break
		}
	}
	return out, nil
}

// frozenIdentityRev 是快照身份行的格式版本：1 起含用户头像与顾问头像。更早的行（rev 缺省为 0）读出时按当前设置补上这两项。
const frozenIdentityRev = 1

// frozenIdentity 是快照身份行的载荷（PublicShareIdentity 加格式版本）。
type frozenIdentity struct {
	apigen.PublicShareIdentity
	Rev int `json:"rev,omitempty"`
}

// PublicIdentity 对应 `GET public/shares/{slug}/identity`（见 identityOf）。不存在、已撤销或线程已删除 → ErrNotFound。
func (s *Service) PublicIdentity(ctx context.Context, slug string) (apigen.PublicShareIdentity, error) {
	sh, err := s.activeBySlug(ctx, slug)
	if err != nil {
		return apigen.PublicShareIdentity{}, err
	}
	return s.identityOf(ctx, sh)
}

// identityOf 返回分享的身份：快照分享返回创建时固化的（升级前创建、没有身份行的返回 `{roles: []}`；格式版本早于
// frozenIdentityRev 的按当前设置补上用户头像与顾问头像）；实时分享按当前设置与当前范围现算。线程已删除 → ErrNotFound。
func (s *Service) identityOf(ctx context.Context, sh db.ThreadShare) (apigen.PublicShareIdentity, error) {
	if sh.Mode != string(apigen.ShareModeSnapshot) {
		sc, err := s.scopeOf(ctx, sh)
		if err != nil {
			return apigen.PublicShareIdentity{}, err
		}
		return s.buildIdentity(ctx, sc)
	}
	if _, err := s.getThread(ctx, sh.ThreadID); err != nil {
		return apigen.PublicShareIdentity{}, err
	}
	out := apigen.PublicShareIdentity{Roles: []apigen.PublicRoleIdentity{}}
	payload, err := s.st.Q.GetThreadShareIdentity(ctx, sh.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	var fz frozenIdentity
	if err := json.Unmarshal([]byte(payload), &fz); err != nil {
		return apigen.PublicShareIdentity{}, err
	}
	out = fz.PublicShareIdentity
	if out.Roles == nil {
		out.Roles = []apigen.PublicRoleIdentity{}
	}
	if fz.Rev < frozenIdentityRev {
		if out.User, err = s.userFace(ctx); err != nil {
			return apigen.PublicShareIdentity{}, err
		}
		if !slices.ContainsFunc(out.Agents, func(a apigen.PublicAgentIdentity) bool { return a.Name == advisorAgent }) {
			sc, err := s.scopeOf(ctx, sh)
			if err != nil {
				return apigen.PublicShareIdentity{}, err
			}
			if err := s.addAdvisorIdentity(ctx, sc, &out); err != nil {
				return apigen.PublicShareIdentity{}, err
			}
		}
	}
	return out, nil
}

// snapshotIdentity 是创建快照时固化的身份：sc 是刚扫描过的范围（record 记着放行的每行摘要），按只读副本计算，
// 把 record 当作快照摘要——扫描之后、身份计算之前被改写的行不算，与快照只固化扫过的内容一致；副本不写 record。
func (s *Service) snapshotIdentity(ctx context.Context, sc *scope) (apigen.PublicShareIdentity, error) {
	frozen := *sc
	frozen.digest, frozen.record = sc.record, nil
	return s.buildIdentity(ctx, &frozen)
}

// freezeIdentity 是快照创建时写进身份行的载荷。
func freezeIdentity(id apigen.PublicShareIdentity) ([]byte, error) {
	return json.Marshal(frozenIdentity{PublicShareIdentity: id, Rev: frozenIdentityRev})
}

// userFace 返回用户头像；没设时为 nil。
func (s *Service) userFace(ctx context.Context) (*apigen.AvatarIdentity, error) {
	u, err := s.st.Q.GetOwnerUserIdentity(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a := apigen.AvatarIdentity{AvatarIcon: nonEmpty(u.UserAvatarIcon), AvatarImage: nonEmpty(u.UserAvatarImage)}
	if a.AvatarIcon == nil && a.AvatarImage == nil {
		return nil, nil
	}
	return &a, nil
}

// advisorAgent 是顾问消息在 agent 头像设置里的名字（站内「子 agent → advisor」）。
const advisorAgent = "advisor"

// addAgentIdentities 填 out.Agents：范围内活动分支上 task 工具调用用到、且设了自定义头像的子 agent（按首次用到排序），
// 再加上出现了顾问消息时的顾问。agent 名在公开的工具卡片里本就可见，所以按名字明文对应，不做 role 那种不透明键。
func (s *Service) addAgentIdentities(ctx context.Context, sc *scope, out *apigen.PublicShareIdentity) error {
	rows, err := s.st.Q.ListTaskCallEntries(ctx, db.ListTaskCallEntriesParams{ThreadID: sc.thread.ID, UntilSeq: sc.until})
	if err != nil {
		return err
	}
	branch := make([]transcript.Entry, 0, len(rows))
	for _, r := range rows {
		if sc.on(r.Seq) {
			branch = append(branch, transcript.Entry{Seq: r.Seq, Type: r.Type, Payload: r.Payload})
		}
	}
	for _, name := range transcript.UsedAgents(branch) {
		if err := s.addAgentFace(ctx, name, out); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(out.Agents, func(a apigen.PublicAgentIdentity) bool { return a.Name == advisorAgent }) {
		return nil
	}
	return s.addAdvisorIdentity(ctx, sc, out)
}

// addAdvisorIdentity 在范围内公开的条目里有顾问消息时，把设了自定义头像的顾问加进 out.Agents。原始 payload 上的子串
// 只用来挑候选，以清洗后的公开视图为准：隐藏（display:false）的、（快照）创建后被改写的、只在嵌套字段里出现
// `"customType":"advisor"` 的都不算。
func (s *Service) addAdvisorIdentity(ctx context.Context, sc *scope, out *apigen.PublicShareIdentity) error {
	rows, err := s.st.Q.ListAdvisorEntries(ctx, db.ListAdvisorEntriesParams{ThreadID: sc.thread.ID, UntilSeq: sc.until})
	if err != nil {
		return err
	}
	for _, r := range rows {
		pe, ok := sc.peek(r)
		if !ok {
			continue
		}
		var p struct {
			CustomType string `json:"customType"`
		}
		if json.Unmarshal(pe.Payload, &p) == nil && p.CustomType == advisorAgent {
			return s.addAgentFace(ctx, advisorAgent, out)
		}
	}
	return nil
}

// addAgentFace 在 agent name 设了自定义头像时把它加进 out.Agents。
func (s *Service) addAgentFace(ctx context.Context, name string, out *apigen.PublicShareIdentity) error {
	row, err := s.st.Q.GetAgentAvatar(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	icon, image := nonEmpty(row.AvatarIcon), nonEmpty(row.AvatarImage)
	if icon == nil && image == nil {
		return nil
	}
	out.Agents = append(out.Agents, apigen.PublicAgentIdentity{Name: name, AvatarIcon: icon, AvatarImage: image})
	return nil
}
