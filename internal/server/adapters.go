package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/notify"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/realtime"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/sshgw"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// boxThreads 让线程表满足 boxes.Threads：orb 上有 working 的线程就算忙（时段停机据此推迟）。
type boxThreads struct{ st *store.Store }

func (b boxThreads) Busy(ctx context.Context, orbID string) (bool, error) {
	n, err := b.st.Q.CountWorkingThreadsByOrb(ctx, &orbID)
	return n > 0, err
}

// orbsAdapter 让 *orbs.Service 满足 threads.Orbs（处理器参数在 orbs 中是具名函数类型）。
type orbsAdapter struct{ *orbs.Service }

func (a orbsAdapter) Create(ctx context.Context, p threads.OrbCreate) (db.Orb, error) {
	return a.Service.Create(ctx, orbs.CreateParams(p))
}

func (a orbsAdapter) ClaimPool(ctx context.Context, p threads.OrbCreate) (db.Orb, bool) {
	return a.Service.ClaimPool(ctx, orbs.CreateParams(p))
}

func (a orbsAdapter) HandleRequest(m string, fn func(context.Context, string, json.RawMessage) (any, error)) {
	a.Service.HandleRequest(m, fn)
}

func (a orbsAdapter) HandleNotify(m string, fn func(context.Context, string, json.RawMessage)) {
	a.Service.HandleNotify(m, fn)
}

func (a orbsAdapter) HandleStream(t string, fn func(context.Context, string, link.StreamHeader, *link.Stream)) {
	a.Service.HandleStream(t, fn)
}

func (a orbsAdapter) Subscribe(fn func(threads.OrbEvent)) {
	// orbs.Event 另有 Screen（M45 EventDesktop 的屏）；线程服务只需推送整台 orb，不关心是哪块屏
	a.Service.Subscribe(func(e orbs.Event) {
		fn(threads.OrbEvent{OrbID: e.OrbID, Kind: e.Kind, From: e.From, To: e.To, Orb: e.Orb, Seq: e.Seq, Link: e.Link})
	})
}

// revocations 把 auth.Service 的吊销订阅适配为 realtime.Revocations。
type revocations struct{ s *auth.Service }

func (r revocations) Subscribe(fn func(kind, id string)) { _ = r.s.Subscribe(fn) }

func (a orbsAdapter) SetQuiescence(fn func(orbID string, commit func() bool) bool) {
	a.Service.SetQuiescence(fn)
}

// artifactViewers 让 *realtime.Hub 满足 artifacts.ActivityHub（观看者换成 artifacts 包自己的类型）。
type artifactViewers struct{ *realtime.Hub }

func (h artifactViewers) Viewers(id string) []artifacts.Viewer {
	ws := h.Watchers(id)
	out := make([]artifacts.Viewer, len(ws))
	for i, w := range ws {
		out[i] = artifacts.Viewer{Conn: w.Conn, Page: w.Page}
	}
	return out
}

// lazyMemory 让线程服务在记忆服务构造之前就能拿到 threads.MemoryStarter：线程服务必须先于 orb link 构造，
// 记忆服务依赖更晚构造的 orb 与模型路由。agent.start 只发生在 link 建立之后，届时 s.Memory 已就绪。
type lazyMemory struct{ s *Server }

func (m lazyMemory) AgentMemory(ctx context.Context, threadID string, projectID *string) (*apigen.LinkCtlAgentMemory, error) {
	if m.s.Memory == nil {
		return nil, nil
	}
	return m.s.Memory.AgentMemory(ctx, threadID, projectID)
}

func (m lazyMemory) Suspended(ctx context.Context) bool {
	return m.s.Memory != nil && m.s.Memory.Suspended(ctx)
}

func (m lazyMemory) OwnBackend(projectID *string) (string, error) {
	own, err := m.s.Home.MemoryBackend()
	if err != nil || projectID == nil {
		return own, err
	}
	h, err := m.s.ProjectHomes.For(*projectID)
	if err != nil {
		return "", err
	}
	project, err := h.MemoryBackend()
	return cmp.Or(project, own), err
}

// shareSecrets 是分享前密钥扫描的取值来源：密钥库的全部值，加上 SSH 密码登录主机的密码（M18）。M21 起 runner 的
// 无密钥投递校验（orbs.RunnerScreen）用同一来源。
type shareSecrets struct {
	vault *secrets.Vault
	ssh   *sshgw.Service
}

func (s shareSecrets) All(ctx context.Context) (map[string]string, error) {
	return s.withSSH(ctx, s.vault.All)
}

// AllStrict 同 All，但任一条解不开就返回错误（coord 给 Space 协调者脱敏用）。
func (s shareSecrets) AllStrict(ctx context.Context) (map[string]string, error) {
	return s.withSSH(ctx, s.vault.AllStrict)
}

// withSSH 在 all 的结果上并入 SSH 密码（SSH 一侧任一条解不开都返回错误）。
func (s shareSecrets) withSSH(ctx context.Context, all func(context.Context) (map[string]string, error)) (map[string]string, error) {
	out, err := all(ctx)
	if err != nil {
		return nil, err
	}
	pw, err := s.ssh.Secrets(ctx)
	if err != nil {
		return nil, err
	}
	for k, v := range pw {
		out[k] = v
	}
	return out, nil
}

// runnerAgent 组装 runner 线程的 SSH 身份与项目层附加交付（M21，满足 threads.RunnerAgent）：项目主机的 ssh.json 与
// 「公钥 → 线程」登记在 sshgw，被扣下文件的备注写进 runner orb 的事件，已知密钥同分享前扫描。
type runnerAgent struct {
	*sshgw.Service
	orbs    *orbs.Service
	secrets shareSecrets
}

func (r runnerAgent) ProjectSSH(ctx context.Context, threadID string) ([]byte, error) {
	return r.Service.RunnerProjectSSH(ctx, threadID)
}

func (r runnerAgent) KnownSecrets(ctx context.Context) (map[string]string, error) {
	return r.secrets.All(ctx)
}

func (r runnerAgent) NoteWithheld(ctx context.Context, orbID, threadID string, withheld []agentcfg.Withheld) {
	r.orbs.NoteRunnerWithheld(ctx, orbID, threadID, withheld)
}

// mcpGateExec 是 MCP 面守门人卡批准后的执行器（M42 D4）：按重放时的配置把记录里的 tools/call 重放到上游，结果文本由
// coord 截断后回投原对话。服务器已不在配置里 → not_available；连接、协议或工具自报失败 → upstream_failed。
func mcpGateExec(o *orbs.Service) coord.GateExec {
	return func(ctx context.Context, rv db.GateReview) (string, error) {
		text, err := o.ReplayMCP(ctx, json.RawMessage(rv.Request))
		return text, coord.MCPGateError(err)
	}
}

// notifyShares 把公开分享里新发现的密钥命中写成一条系统通知：一轮发现多个分享也只发一条。正文不含密钥名与内容。
func (s *Server) notifyShares(ctx context.Context, n share.Notice) error {
	lang, err := s.Store.Q.GetOwnerLanguage(ctx)
	en := err == nil && apigen.LanguageCode(lang) == apigen.En
	var title, body string
	switch {
	case n.Reset && en:
		title, body = "Secrets in a public share are now masked", "The link still works. Before this upgrade Oryn didn't record which secrets you chose to publish, so all of them are masked. To publish them again, open the share and confirm the list."
	case n.Reset:
		title, body = "公开分享里的密钥先遮住了", "链接照常可用。升级前没有记下你当时确认公开的是哪些密钥，所以先全部遮住。要恢复公开，打开这个分享，看过清单后重新确认。"
	case n.Exposed && en:
		title, body = "A public share showed a secret in plain text", "It is masked now, but visitors could read it before. Replace these secrets, then decide whether to keep the share."
	case n.Exposed:
		title, body = "公开分享曾以明文露出密钥", "现在已经遮住，但之前能被访客读到。请更换这些密钥，再决定是否保留分享。"
	case en:
		title, body = "Secrets masked in a public share", "New content contains saved secrets. Visitors only see the masked version."
	default:
		title, body = "公开分享里的密钥已遮住", "新内容里出现了已知密钥，访客看到的是遮挡后的内容。"
	}
	link := "/t/" + n.Shares[0].ThreadID
	if len(n.Shares) > 1 {
		many := "%s（%d 个分享）"
		if en {
			many = "%s (%d shares)"
		}
		title, link = fmt.Sprintf(many, title, len(n.Shares)), "/settings/sharing"
	}
	return s.Notify.PostSystem(ctx, notify.KindError, title, body, link)
}
