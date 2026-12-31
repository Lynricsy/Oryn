package relayquota

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	fetchTimeout = 10 * time.Second
	maxBody      = 256 << 10
	// maxRefusal 是 4xx 的说明最多读多少。
	maxRefusal = 16 << 10
	// maxRetryAfter 是照着对方的 Retry-After 最多等多久。
	maxRetryAfter = 24 * time.Hour
)

var (
	errBlocked  = errors.New("地址不能连")
	errInsecure = errors.New("公网地址要用 https")
)

// metadata 是云主机的元数据服务里不在链路本地段的那些；链路本地段（169.254/16、fe80::/10）整段不连。
var metadata = map[netip.Addr]bool{
	netip.MustParseAddr("100.100.100.200"): true,
	netip.MustParseAddr("fd00:ec2::254"):   true,
}

// allowed 核对实际要连的 IP：内网可以（反代常在内网），云主机元数据不行；明文 http 只给本机和内网用。
func allowed(ip netip.Addr, scheme string) error {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || metadata[ip] {
		return errBlocked
	}
	if scheme != "https" && !aiconsent.IsLocalHost(ip.String()) {
		return errInsecure
	}
	return nil
}

// answer 是一次成功的返回；wait 是对方要求多久以后再来。
type answer struct {
	body any
	wait time.Duration
}

func fail(code apigen.RelayQuotaErrorCode) *apigen.RelayQuotaError {
	return &apigen.RelayQuotaError{Code: code}
}

// credential 是放进请求头的令牌。
type credential struct{ header, value string }

func bearer(token string) credential {
	if token == "" {
		return credential{}
	}
	return credential{"Authorization", "Bearer " + token}
}

// fetch 用 GET 取一次额度，不跟跳转。令牌只会发给 raw 自己的地址。
func fetch(ctx context.Context, raw string, c credential) (answer, *apigen.RelayQuotaError) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return answer{}, fail(apigen.RelayErrUnreachable)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Oryn")
	if c.header != "" {
		req.Header.Set(c.header, c.value)
	}
	tr := &http.Transport{DisableKeepAlives: true, TLSHandshakeTimeout: fetchTimeout}
	if proxy, _ := http.ProxyFromEnvironment(req); proxy != nil {
		// 控制面自己要经代理上网：连的是代理，所以先解析一遍目标地址再交给它
		if err := lookup(ctx, req.URL); err != nil {
			return answer{}, failure(err)
		}
		tr.Proxy = http.ProxyURL(proxy)
	} else {
		// 域名解析之后、连接建立之前检查，DNS 重绑定绕不过去
		tr.DialContext = (&net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return errBlocked
			}
			return allowed(ap.Addr(), req.URL.Scheme)
		}}).DialContext
	}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return answer{}, failure(err)
	}
	defer resp.Body.Close()
	out := answer{wait: retryAfter(resp.Header.Get("Retry-After"))}
	if resp.StatusCode/100 == 4 {
		// sub2api 的拒绝要看是谁说的；读不出来就当没有
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxRefusal))
		_ = json.Unmarshal(b, &out.body)
	}
	switch c := resp.StatusCode; {
	case c/100 == 2:
	case c/100 == 3:
		e := &apigen.RelayQuotaError{Code: apigen.RelayErrRedirect, Status: &c}
		if u, err := resp.Location(); err == nil {
			e.Host = new(cut(clean(u.Host), maxText))
		}
		return out, e
	case c == http.StatusUnauthorized || c == http.StatusForbidden:
		return out, &apigen.RelayQuotaError{Code: apigen.RelayErrUnauthorized, Status: &c}
	case c == http.StatusNotFound || c == http.StatusMethodNotAllowed || c == http.StatusGone || c == http.StatusNotImplemented:
		return out, &apigen.RelayQuotaError{Code: apigen.RelayErrNotFound, Status: &c}
	case c == http.StatusTooManyRequests || c == http.StatusServiceUnavailable:
		return out, &apigen.RelayQuotaError{Code: apigen.RelayErrBusy, Status: &c}
	default:
		return out, &apigen.RelayQuotaError{Code: apigen.RelayErrStatus, Status: &c}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		if e := failure(err); e.Code == apigen.RelayErrTimeout {
			return out, e
		}
		return out, fail(apigen.RelayErrIncomplete)
	}
	if len(b) > maxBody {
		return out, fail(apigen.RelayErrTooLarge)
	}
	if json.Unmarshal(b, &out.body) != nil {
		return out, fail(apigen.RelayErrNotJSON)
	}
	return out, nil
}

// lookup 解析目标主机并逐个核对 IP。
func lookup(ctx context.Context, u *url.URL) error {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return err
	}
	for _, ip := range ips {
		if err := allowed(ip, u.Scheme); err != nil {
			return err
		}
	}
	return nil
}

func failure(err error) *apigen.RelayQuotaError {
	var (
		ne   net.Error
		dns  *net.DNSError
		cert *tls.CertificateVerificationError
		rec  tls.RecordHeaderError
	)
	switch {
	case errors.Is(err, errBlocked):
		return fail(apigen.RelayErrBlockedAddress)
	case errors.Is(err, errInsecure):
		return fail(apigen.RelayErrInsecureURL)
	case errors.As(err, &dns) && dns.IsNotFound:
		return fail(apigen.RelayErrUnknownHost)
	case errors.As(err, &cert) || errors.As(err, &rec) || errors.Is(err, http.ErrSchemeMismatch):
		return fail(apigen.RelayErrTLS)
	case errors.As(err, &ne) && ne.Timeout():
		return fail(apigen.RelayErrTimeout)
	default:
		return fail(apigen.RelayErrUnreachable)
	}
}

func retryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return min(time.Duration(min(n, 1e6))*time.Second, maxRetryAfter)
	}
	if t, err := http.ParseTime(v); err == nil {
		return min(max(0, time.Until(t)), maxRetryAfter)
	}
	return 0
}

// checkURL 校验主人填的单独地址。
func checkURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	switch {
	case err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "":
		return "", invalid("地址要以 http:// 或 https:// 开头")
	case u.User != nil:
		return "", invalid("地址里不能带用户名和密码，令牌填在下面")
	case len(raw) > 2048:
		return "", invalid("地址太长")
	}
	u.Fragment, u.RawFragment = "", ""
	return u.String(), nil
}

// endpoints 由供应商自己的地址得出要试的两个接口：约定接口与 codex-lb 的用量接口。只换路径，不换主机。
func endpoints(base string) (contractURL, codexURL string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
		return "", "", false
	}
	root := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1")
	at := func(root, path string) string {
		return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: root + path}).String()
	}
	return at(root, "/v1/quotas"), at(strings.TrimSuffix(root, "/backend-api/codex"), "/v1/usage"), true
}

func origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}
