package onepassword

import (
	"net"
	"net/url"
	"strings"

	"golang.org/x/net/idna"
)

// site 是规整后的网址：协议、主机名（小写、ASCII、无末尾点）与端口（缺省端口也写出）。
type site struct {
	scheme, host, port string
}

// origin 是 site 的 origin 串，缺省端口省略。
func (s site) origin() string {
	h := s.host
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	if s.port != defaultPort(s.scheme) {
		h += ":" + s.port
	}
	return s.scheme + "://" + h
}

func defaultPort(scheme string) string {
	if scheme == "http" {
		return "80"
	}
	return "443"
}

// parseTarget 解析浏览器里的页面地址：只接受带主机名的 http(s)。
func parseTarget(raw string) (site, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return site{}, false
	}
	return siteOf(u)
}

// parseSaved 解析登录项保存的网址：没写协议的按 https。
func parseSaved(raw string) (site, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return site{}, false
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return site{}, false
	}
	return siteOf(u)
}

func siteOf(u *url.URL) (site, bool) {
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return site{}, false
	}
	host, ok := normHost(u.Hostname())
	if !ok {
		return site{}, false
	}
	port := u.Port()
	if port == "" {
		port = defaultPort(scheme)
	}
	if !validPort(port) {
		return site{}, false
	}
	return site{scheme: scheme, host: host, port: port}, true
}

func validPort(p string) bool {
	if len(p) > 5 {
		return false
	}
	n := 0
	for _, c := range p {
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	return n >= 1 && n <= 65535
}

// normHost 把主机名规整成小写 ASCII：去掉末尾的点，国际化域名转成 punycode。
func normHost(h string) (string, bool) {
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if h == "" {
		return "", false
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.String(), true
	}
	for i := range len(h) {
		if h[i] >= 0x80 {
			a, err := idna.Lookup.ToASCII(h)
			if err != nil || a == "" {
				return "", false
			}
			return strings.ToLower(a), true
		}
	}
	return h, true
}

// matches 报告页面 t 是否属于保存的网址 saved：协议与端口相同，主机名相同或 t 的主机是它的子域名。
// 子域名只对带点的域名生效（保存成 `com`、`localhost` 或 IP，或页面是 IP 时只认完全相同）。
func (saved site) matches(t site) bool {
	if saved.scheme != t.scheme || saved.port != t.port {
		return false
	}
	if saved.host == t.host {
		return true
	}
	if !strings.Contains(saved.host, ".") || net.ParseIP(saved.host) != nil || net.ParseIP(t.host) != nil {
		return false
	}
	return strings.HasSuffix(t.host, "."+saved.host)
}

// matchAny 报告保存的网址里是否有一个与页面 t 匹配。
func matchAny(urls []opURL, t site) bool {
	for _, u := range urls {
		if s, ok := parseSaved(u.Href); ok && s.matches(t) {
			return true
		}
	}
	return false
}
