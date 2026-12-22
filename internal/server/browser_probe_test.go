package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/webui"
)

// 网页在真实控制面上的浏览器探针的服务端：设了 ORYN_WEB_CSP_PROBE 时起全栈（真实 orynd + process 驱动的 orbd + fakeomp），
// 页面、CSP 与接口都是线上那一份，把地址与会话写进该文件，再等 web/scripts/web-csp-probe.ts 用 Chromium 走完各功能。
// 未设时跳过，不影响 go test ./...。
//
// 为什么要真实控制面：dev:mock 由 Vite 提供页面，接口由浏览器里的 mock 应答，请求不经过 CSP；`connect-src 'self'` 挡掉
// `fetch(blob:)` 这类问题在 mock 与 jsdom 里都看不出来。

type webProbeManifest struct {
	URL     string `json:"url"`
	Session string `json:"session"`
	// Orb 上跑着项目仓库，脚本在它上面开工作线程（附件走线程附件）；Space 是 Space 协调对话（附件走文件库）。
	Orb   string `json:"orb"`
	Space string `json:"space"`
	// Home 是这台 orb 的家目录：脚本从 agent 的会话文件与投递下来的附件看它实际收到了什么图片。
	Home string `json:"home"`
	Done string `json:"done"`
}

func TestWebCSPProbeServer(t *testing.T) {
	out := os.Getenv("ORYN_WEB_CSP_PROBE")
	if out == "" {
		t.Skip("只在 web/scripts/web-csp-probe.ts 里运行")
	}
	if _, ok := webui.Asset("index.html"); !ok {
		t.Fatal("orynd 没有嵌入 Web 产物，先运行 make web")
	}
	// 托管项目经 orb 的 egress 代理克隆；宿主的 NO_PROXY 含 localhost 时 git 会绕过它，拿不到凭据
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	// 浏览器从 public_url 打开页面：Origin 校验、会话 Cookie、artifact 帧都按它算
	s, _ := newM9Stack(t, func(c *config.Orynd) {
		c.PublicURL = "http://" + strings.Replace(c.Listen[0], "127.0.0.1", "localhost", 1)
		c.PortalDomain = "localhost"
	})

	// 首次使用的「数据会发给哪些服务」同意框会挡住整个页面：先登记所有者并同意当前全部接收方
	require.NoError(t, s.srv.Store.Q.CreateOwner(context.Background(), db.CreateOwnerParams{DisplayName: "probe", UserHandle: []byte("probe"), CreatedAt: 1}))
	var consent apigen.AiDataConsent
	s.rest("GET", "/api/v1/settings/ai-data-consent", nil, &consent, 200)
	ids := []string{}
	for _, r := range consent.Recipients {
		ids = append(ids, r.ID)
	}
	s.rest("PUT", "/api/v1/settings/ai-data-consent", map[string]any{"recipientIds": ids}, nil, 200)

	session, err := auth.CreateWebSession(context.Background(), s.srv.Store, "web-csp-probe")
	require.NoError(t, err)
	var prj struct {
		ID string `json:"id"`
	}
	s.rest("POST", "/api/v1/projects", map[string]any{"name": "probe", "hosted": true}, &prj, 201)
	var created struct {
		Thread threadView `json:"thread"`
	}
	s.rest("POST", "/api/v1/threads", map[string]any{
		"prompt": "csp probe", "projectId": prj.ID,
		"executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"},
	}, &created, 201)
	orb := s.idle(created.Thread.ID).OrbID

	var sp apigen.Space
	s.rest("POST", "/api/v1/spaces", map[string]any{"name": "Probe", "goal": "csp", "projectId": prj.ID}, &sp, 201)

	s.idle(sp.ThreadID)

	finished := make(chan struct{})
	ctl := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
		close(finished)
	}), "")
	defer ctl.Close()
	b, err := json.Marshal(webProbeManifest{URL: s.cfg.PublicURL, Session: session, Orb: orb, Space: sp.ThreadID, Home: s.drv.HomeDir(orb), Done: ctl.URL})
	require.NoError(t, err)
	// 先写临时文件再改名：脚本看到文件时内容已完整
	require.NoError(t, os.WriteFile(out+".tmp", b, 0o600))
	require.NoError(t, os.Rename(out+".tmp", out))
	limit := 10 * time.Minute
	if d, err := time.ParseDuration(os.Getenv("ORYN_WEB_CSP_PROBE_HOLD")); err == nil {
		limit = d // 本地手工排查时让控制面多留一会儿
	}
	select {
	case <-finished:
	case <-time.After(limit):
		t.Fatal("探针脚本没有在时限内跑完")
	}
}
