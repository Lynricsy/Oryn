// Package favicon 为转录里的站点标记（web_search 来源、fetch / browser / read 的网址）代取网站图标：
// 浏览器只请求同源的 `GET /api/v1/favicon?host=`，由控制面直接向该站点取，第三方图标服务不会看到主人访问了哪些站点。
//
// 取法：先读站点首页 `<head>` 里的 `<link rel="icon">` 等声明（取最接近 32px 的一个），没有或取失败再试 `/favicon.ico`。
// 只连公网地址（egress.DialPublic，域名解析之后检查实际 IP，DNS 重绑定无效）、只走 https、跟随至多 3 次重定向、
// 首页只读前 256 KiB、图标不超过 MaxIconBytes；只接受按内容探测为 png / jpeg / gif / webp / ico 的字节
// （SVG 可携带脚本，不接受）。结果按主机缓存在内存里：取到的缓存一天，取不到的缓存一小时，同一主机并发请求只取一次。
package favicon

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/sync/singleflight"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/egress"
)

// MaxIconBytes 是单个图标的字节上限（典型 favicon 在 1–20 KiB，多尺寸 ico 也很少过 100 KiB）。
const MaxIconBytes = 256 << 10

const (
	maxPageBytes = 256 << 10
	maxRedirects = 3
	fetchTimeout = 8 * time.Second
	okTTL        = 24 * time.Hour
	missTTL      = time.Hour
	// maxEntries 是缓存的主机数上限；满了先清掉过期的，仍然满就整体清空（图标随时可以重取）。
	maxEntries = 2048
	// wantSize 是选图标时的目标边长：站点标记显示 16–18px，按 2x 屏取 32px 左右的最清楚。
	wantSize = 32
)

// ErrInvalidHost 表示主机名不合法、是 IP 字面量或指向本机与内网。
var ErrInvalidHost = errors.New("favicon: invalid host")

// ErrNotFound 表示站点没有可用的图标（或取图标失败）。
var ErrNotFound = errors.New("favicon: no icon")

// Icon 是取到的图标。
type Icon struct {
	Type  string
	Bytes []byte
}

type entry struct {
	icon    *Icon
	expires time.Time
}

// Service 是带缓存的图标抓取器。零值不可用，用 New 创建。
type Service struct {
	client *http.Client
	now    func() time.Time

	mu    sync.Mutex
	cache map[string]entry
	group singleflight.Group
}

// New 返回只连公网地址的抓取器。
func New() *Service {
	return newService(egress.DialPublic, nil)
}

// newService 用给定的拨号函数与 TLS 配置创建抓取器（测试把公网主机名拨到本地测试服务器、信任它的证书）。
func newService(dial func(ctx context.Context, network, addr string) (net.Conn, error), tlsConfig *tls.Config) *Service {
	transport := &http.Transport{
		DialContext:           dial,
		TLSClientConfig:       tlsConfig,
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		MaxIdleConnsPerHost:   1,
		IdleConnTimeout:       30 * time.Second,
	}
	return &Service{
		client: &http.Client{
			Transport: transport,
			Timeout:   fetchTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) > maxRedirects {
					return errors.New("favicon: too many redirects")
				}
				if req.URL.Scheme != "https" {
					return errors.New("favicon: redirect leaves https")
				}
				return nil
			},
		},
		now:   time.Now,
		cache: map[string]entry{},
	}
}

// NormalizeHost 校验并规范化主机名：小写、去掉结尾的点与 `www.` 之外不做改写；拒绝 IP 字面量、带端口或路径的值、
// 本机与内网主机名（aiconsent.IsLocalHost），以及不像域名的值。
func NormalizeHost(raw string) (string, error) {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if host == "" || len(host) > 253 || strings.ContainsAny(host, ":/@?#[]\\ ") || aiconsent.IsLocalHost(host) {
		return "", ErrInvalidHost
	}
	if net.ParseIP(host) != nil {
		return "", ErrInvalidHost
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", ErrInvalidHost
		}
		for _, c := range label {
			// 国际化域名在 URL 里本就是 punycode（xn--…）；直接给 Unicode 的也放行，由 URL 解析与 DNS 处理
			if !(c == '-' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c > 0x7f) {
				return "", ErrInvalidHost
			}
		}
	}
	return host, nil
}

// Get 返回 host 的图标；host 须先经 NormalizeHost。没有图标时返回 ErrNotFound。
func (s *Service) Get(ctx context.Context, host string) (*Icon, error) {
	if icon, ok := s.cached(host); ok {
		if icon == nil {
			return nil, ErrNotFound
		}
		return icon, nil
	}
	// 抓取不随某一个请求取消：结果对同一主机的所有等待者与之后的请求都有用
	v, _, _ := s.group.Do(host, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*fetchTimeout)
		defer cancel()
		icon := s.fetch(ctx, host)
		s.store(host, icon)
		return icon, nil
	})
	icon, _ := v.(*Icon)
	if icon == nil {
		return nil, ErrNotFound
	}
	return icon, nil
}

func (s *Service) cached(host string) (*Icon, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.cache[host]
	if !ok || s.now().After(e.expires) {
		return nil, false
	}
	return e.icon, true
}

func (s *Service) store(host string, icon *Icon) {
	ttl := okTTL
	if icon == nil {
		ttl = missTTL
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cache) >= maxEntries {
		for k, e := range s.cache {
			if now.After(e.expires) {
				delete(s.cache, k)
			}
		}
		if len(s.cache) >= maxEntries {
			clear(s.cache)
		}
	}
	s.cache[host] = entry{icon: icon, expires: now.Add(ttl)}
}

// fetch 依次尝试首页声明的图标与 /favicon.ico；都不行返回 nil。
func (s *Service) fetch(ctx context.Context, host string) *Icon {
	home := &url.URL{Scheme: "https", Host: host, Path: "/"}
	if href, base := s.declared(ctx, home); href != "" {
		if u, err := base.Parse(href); err == nil && u.Scheme == "https" {
			if icon := s.icon(ctx, u); icon != nil {
				return icon
			}
		}
	}
	return s.icon(ctx, home.ResolveReference(&url.URL{Path: "/favicon.ico"}))
}

// declared 读首页 <head>，返回最合适的图标地址与解析它用的基准地址（重定向之后的最终地址，或 <base href>）。
func (s *Service) declared(ctx context.Context, home *url.URL) (string, *url.URL) {
	resp, err := s.get(ctx, home, "text/html,application/xhtml+xml")
	if err != nil {
		return "", home
	}
	defer resp.Body.Close()
	base := resp.Request.URL
	if resp.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "html") {
		return "", base
	}
	href, baseHref := pickIcon(io.LimitReader(resp.Body, maxPageBytes))
	if baseHref != "" {
		if b, err := base.Parse(baseHref); err == nil {
			base = b
		}
	}
	return href, base
}

// icon 取一个图标地址；状态、大小或内容类型不符时返回 nil。
func (s *Service) icon(ctx context.Context, u *url.URL) *Icon {
	resp, err := s.get(ctx, u, "image/*")
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > MaxIconBytes {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxIconBytes+1))
	if err != nil || len(b) == 0 || len(b) > MaxIconBytes {
		return nil
	}
	typ := sniff(b)
	if typ == "" {
		return nil
	}
	return &Icon{Type: typ, Bytes: b}
}

func (s *Service) get(ctx context.Context, u *url.URL, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	// 有的站点对没有 UA 的请求回 403；不带 Cookie、Referer
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Oryn favicon fetcher)")
	return s.client.Do(req)
}

// sniff 按内容判定图标类型；只认安全栅格图片与 ico（SVG、HTML 等一律返回空串）。
func sniff(b []byte) string {
	if len(b) >= 4 && bytes.Equal(b[:4], []byte{0, 0, 1, 0}) {
		return "image/x-icon"
	}
	switch ct := http.DetectContentType(b); ct {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/x-icon":
		return ct
	}
	return ""
}

// pickIcon 扫描 <head> 里的 <link>，返回最合适的图标 href 与 <base href>。rel 含 `icon` 或 `apple-touch-icon`
// 的都算候选（`shortcut icon` 也是）；SVG 不要；按 sizes 与 32px 的差距取最小，
// 没写 sizes 的普通 icon 当作 32px（通常就是 favicon），apple-touch-icon 没写 sizes 当作 180px。
func pickIcon(r io.Reader) (href, base string) {
	z := html.NewTokenizer(r)
	best := -1
	for {
		switch z.Next() {
		case html.ErrorToken:
			return href, base
		case html.EndTagToken:
			if name, _ := z.TagName(); string(name) == "head" {
				return href, base
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			switch string(name) {
			case "body":
				return href, base
			case "base":
				for hasAttr {
					var k, v []byte
					k, v, hasAttr = z.TagAttr()
					if string(k) == "href" && base == "" {
						base = strings.TrimSpace(string(v))
					}
				}
			case "link":
				var rel, h, sizes, typ string
				for hasAttr {
					var k, v []byte
					k, v, hasAttr = z.TagAttr()
					switch string(k) {
					case "rel":
						rel = strings.ToLower(string(v))
					case "href":
						h = strings.TrimSpace(string(v))
					case "sizes":
						sizes = strings.ToLower(string(v))
					case "type":
						typ = strings.ToLower(string(v))
					}
				}
				rels := strings.Fields(rel)
				touch := slices.Contains(rels, "apple-touch-icon")
				if h == "" || !touch && !slices.Contains(rels, "icon") ||
					strings.Contains(typ, "svg") || strings.HasSuffix(strings.ToLower(strings.SplitN(h, "?", 2)[0]), ".svg") {
					continue
				}
				size := iconSize(sizes, touch)
				if d := abs(size - wantSize); best < 0 || d < best {
					best, href = d, h
				}
			}
		}
	}
}

// iconSize 读 sizes（`16x16 32x32`、`any`）里最接近目标的边长；没写时按种类给默认值。
func iconSize(sizes string, touch bool) int {
	size := wantSize
	if touch {
		size = 180
	}
	best := -1
	for _, f := range strings.Fields(sizes) {
		w, _, ok := strings.Cut(f, "x")
		n, err := strconv.Atoi(w)
		if !ok || err != nil || n <= 0 {
			continue
		}
		if best < 0 || abs(n-wantSize) < abs(best-wantSize) {
			best = n
		}
	}
	if best > 0 {
		return best
	}
	return size
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
