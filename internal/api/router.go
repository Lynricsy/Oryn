// Package api 组装控制面的 HTTP 路由与 REST 处理器。
package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/clientip"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/fault"
	"github.com/Lynricsy/Oryn/internal/runnerdist"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/version"
	"github.com/Lynricsy/Oryn/internal/webui"
)

// Deps 是路由所需的依赖。
type Deps struct {
	Config config.Orynd
	Store  *store.Store
	// AuthMiddleware 保护 /api/v1 下除免鉴权路径外的全部端点；为 nil 时不鉴权（仅测试）。
	AuthMiddleware func(http.Handler) http.Handler
	// Mounts 是额外挂载的非 REST 处理器（provider 协议、orb link、WebSocket、portal 握手），键为 chi 路由模式。
	Mounts map[string]http.Handler
	// Portal 是 portal 数据面的主机分流中间件（未配置 portal_domain 时为 nil）：先于全部路由执行，
	// portal 主机的请求永远到不了 /api/v1、link 与 SPA。
	Portal func(http.Handler) http.Handler
	// FrameSrc 是 SPA CSP 的 frame-src 源（portal 泛域名；未启用为空）。
	FrameSrc string
	// SetupCommand 是在这台机器上重新打印初始化链接的命令（cmd/orynd 按自己的启动方式给出）；还没有所有者时登录页显示它。
	SetupCommand string
	// RunnerDist 是分发给桌面 App 本机 Agent 的 orbd（nil = 没有，列表为空、下载 404）。
	RunnerDist runnerdist.Source
}

// Server 实现 apigen.ServerInterface。各领域在自己的文件里为 *Server 实现方法，
// 未实现的方法由内嵌的 apigen.Unimplemented 返回 501。
type Server struct {
	apigen.Unimplemented
	Deps
	area
	// extCreateMu 串行化对外建线程的「每小时上限计数 + 建线程」（external_threads.go），与 coord 的 createMu 同理。
	extCreateMu sync.Mutex
}

// publicPaths 是 /api/v1 下免鉴权的路径；另外 /provider/v1/ 前缀由 provider 令牌自行鉴权，
// /api/v1/public/ 前缀是公开分享的匿名只读接口（以 slug 为能力令牌）。
var publicPaths = map[string]bool{
	"/healthz":                           true,
	"/api/v1/auth/state":                 true,
	"/api/v1/auth/setup/begin":           true,
	"/api/v1/auth/setup/finish":          true,
	"/api/v1/auth/login/begin":           true,
	"/api/v1/auth/login/finish":          true,
	"/api/v1/auth/recovery":              true,
	"/api/v1/auth/password/setup/begin":  true,
	"/api/v1/auth/password/setup/finish": true,
	"/api/v1/auth/password/login":        true,
	"/api/v1/devices/pair/start":         true,
	"/api/v1/devices/pair/poll":          true,
}

// publicRequest 报告请求是否免鉴权（publicPaths、/provider/v1/ 与 /api/v1/public/ 前缀）。含编码字符（如 %2F）的路径
// 一律按受保护处理：chi 按 RawPath 路由，解码后的 Path 与实际命中的路由可能不一致。NewRouter 与默认拒绝的路由遍历测试共用。
func publicRequest(req *http.Request) bool {
	return req.URL.RawPath == "" &&
		(publicPaths[req.URL.Path] || strings.HasPrefix(req.URL.Path, "/provider/v1/") ||
			strings.HasPrefix(req.URL.Path, "/api/v1/public/"))
}

// NewRouter 返回控制面根路由。
func NewRouter(s *Server) http.Handler {
	r := chi.NewRouter()
	r.Use(clientip.Trusted, middleware.Recoverer)
	if s.Portal != nil {
		r.Use(s.Portal)
	}
	for pattern, h := range s.Mounts {
		r.Handle(pattern, h)
	}
	r.Group(func(r chi.Router) {
		r.Use(compressMiddleware)
		if s.AuthMiddleware != nil {
			authMW := s.AuthMiddleware
			r.Use(func(next http.Handler) http.Handler {
				protected := authMW(next)
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if publicRequest(req) {
						next.ServeHTTP(w, req)
						return
					}
					protected.ServeHTTP(w, req)
				})
			})
		}
		apigen.HandlerWithOptions(s, apigen.ChiServerOptions{
			BaseRouter:       r,
			ErrorHandlerFunc: paramError,
		})
		// 服务端路径前缀下没有路由的请求一律 404 JSON，不回落到 SPA（否则客户端拿到 200 text/html）。
		// 放在鉴权组里：匿名请求与真实端点一样先过鉴权（免鉴权前缀直接 404）。
		for _, prefix := range serverPrefixes {
			r.Handle(prefix, http.HandlerFunc(notFound))
			r.Handle(prefix+"/*", http.HandlerFunc(notFound))
		}
	})
	r.Handle("/*", compressMiddleware(webui.Handler(s.FrameSrc, s.Config.Artifacts.Office.URL)))
	return r
}

// serverPrefixes 是只属于服务端的路径前缀（REST、provider 协议、orb link），不提供给 SPA 路由。
var serverPrefixes = []string{"/api", "/provider", "/orb"}

// notFound 写出 404 {code:"not_found"}。
func notFound(w http.ResponseWriter, _ *http.Request) {
	WriteError(w, http.StatusNotFound, "not_found", "no such endpoint")
}

// paramError 把参数绑定错误写成 400 {code:"bad_request"}（NewRouter 与 NewInternal 共用）。
func paramError(w http.ResponseWriter, _ *http.Request, err error) {
	WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
}

// GetHealthz 返回 {"ok":true,"version":"…"}，免鉴权（见 publicPaths）。
func (s *Server) GetHealthz(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "version": version.Version})
}

// jsonResponse 在编码器第一次写出时才提交状态码，省去整份响应的二次缓冲和复制。
type jsonResponse struct {
	w      http.ResponseWriter
	status int
}

func (r *jsonResponse) Write(p []byte) (int, error) {
	if r.status != 0 {
		r.w.WriteHeader(r.status)
		r.status = 0
	}
	return r.w.Write(p)
}

// WriteJSON 以 JSON 写出响应体。编码失败（如值里有 NaN / ±Inf）时回 500 JSON 错误；
// 已开始写出后的网络错误不能再追加错误体。
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	out := jsonResponse{w: w, status: status}
	if err := json.NewEncoder(&out).Encode(v); err != nil && out.status != 0 {
		slog.Error("api: 编码 JSON 响应失败", "status", status, "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"code":"internal","message":"failed to encode response"}` + "\n"))
	}
}

// writeInternalErr 写出没有归类的内部错误：数据库忙回可重试的 503，磁盘满回 507，其余 500；原文只进日志。
func writeInternalErr(w http.ResponseWriter, what string, err error) {
	slog.Error("api: "+what, "err", err)
	status, code, msg := fault.Public(err)
	if code == fault.CodeBusy {
		w.Header().Set("Retry-After", "1")
	}
	WriteError(w, status, code, msg)
}

// WriteError 写出 {code, message} 错误体。
func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, map[string]string{"code": code, "message": message})
}
