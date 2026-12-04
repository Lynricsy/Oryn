package browserproxy

import (
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxNameRunes 是代理名字的字符数上限（同 Profile 名）。
const maxNameRunes = 40

// maxCredBytes 是用户名与密码各自的字节上限（RFC 1929）。
const maxCredBytes = 255

// cleanName 校验代理名字：trim 后 1–40 个字符，不含控制字符（规则同 Profile 名）。
func cleanName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" || utf8.RuneCountInString(n) > maxNameRunes || !utf8.ValidString(n) || strings.IndexFunc(n, unicode.IsControl) >= 0 {
		return "", badRequest("代理名字须为 1–40 个字符且不含控制字符")
	}
	return n, nil
}

// proxyURL 是解析后的上游代理地址；user 为空表示没有凭据。
type proxyURL struct {
	scheme, host string
	port         int
	user, pass   string
}

// parseProxyURL 解析主人输入的上游代理地址 `scheme://[user:pass@]host:port`：
// 只接受 http、https、socks5h（socks5 提示改用 socks5h：目标域名一律交给代理解析）；端口必须写明；
// 不能带 path、query、fragment；用户名非空，用户名与密码各不超过 255 字节。上游可以是内网地址（由主人配置、控制面拨号）。
// 错误消息里绝不回显输入（可能带凭据）。
func parseProxyURL(s string) (proxyURL, error) {
	var out proxyURL
	raw := strings.TrimSpace(s)
	u, err := url.Parse(raw)
	if err != nil {
		return out, badRequest("代理地址不是合法的 URL（用户名或密码里的特殊字符要百分号编码）")
	}
	switch u.Scheme {
	case "http", "https", "socks5h":
	case "socks5":
		return out, badRequest("请改用 socks5h://：目标域名一律交给代理解析，不在本地解析")
	default:
		return out, badRequest("代理协议只支持 http、https、socks5h")
	}
	if u.Opaque != "" || u.Host == "" {
		return out, badRequest("代理地址须形如 scheme://host:port")
	}
	if u.Path != "" || u.RawPath != "" {
		return out, badRequest("代理地址不能带路径")
	}
	if u.RawQuery != "" || u.ForceQuery {
		return out, badRequest("代理地址不能带查询串")
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		return out, badRequest("代理地址不能带 fragment")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return out, badRequest("代理地址缺少主机名")
	}
	if u.Port() == "" {
		return out, badRequest("代理地址必须写明端口")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return out, badRequest("代理端口须在 1–65535 之间")
	}
	out = proxyURL{scheme: u.Scheme, host: host, port: port}
	if u.User != nil {
		out.user = u.User.Username()
		out.pass, _ = u.User.Password()
		if out.user == "" {
			return proxyURL{}, badRequest("代理凭据的用户名不能为空")
		}
		if len(out.user) > maxCredBytes || len(out.pass) > maxCredBytes {
			return proxyURL{}, badRequest("代理的用户名与密码各不能超过 255 字节")
		}
	}
	return out, nil
}
