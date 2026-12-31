package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/childproc"
)

// 额度（计划第 1 节）：只经 agy 自己读。先 `agy usage --output-format json`（agy 1.5.22 起），失败退
// `agy -p /usage --output-format json`；两者共用 45 s 期限。结果在内存里缓存 5 分钟（失败的结果缓存 1 分钟，
// 免得设置页每次刷新都拉起一个几百 MB 的 agy）。agy 的 --gemini-dir 只是 acp 子命令的参数，其它子命令用顶层的
// 隐藏参数 --gemini_dir（Magpie 的 usage.mjs，agy 1.5.18 起）。

const (
	quotaTimeout = 45 * time.Second
	quotaTTL     = 5 * time.Minute
	quotaFailTTL = time.Minute
	// quotaOutputMax 是读 agy 输出的上限。
	quotaOutputMax = 4 << 20
)

// CachedQuota 返回缓存里的额度（不触发查询）；没有时 ok 为假。
func (h *Host) CachedQuota() (q agyapi.Quota, ok bool) {
	h.quotaMu.Lock()
	defer h.quotaMu.Unlock()
	if h.quota == nil {
		return agyapi.Quota{}, false
	}
	return *h.quota, true
}

// Quota 返回额度：缓存没过期就用缓存，否则查一次。查询失败时 Quota.Error 说明原因、Groups 沿用上一次成功的结果，
// 同时返回错误。
func (h *Host) Quota(ctx context.Context) (agyapi.Quota, error) { return h.quotaGet(ctx, false) }

// RefreshQuota 立即查一次额度（不看缓存；已有进行中的查询时等它的结果）。
func (h *Host) RefreshQuota(ctx context.Context) (agyapi.Quota, error) { return h.quotaGet(ctx, true) }

func (h *Host) quotaGet(ctx context.Context, force bool) (agyapi.Quota, error) {
	for {
		h.quotaMu.Lock()
		if q := h.quota; q != nil && !force {
			ttl := quotaTTL
			if q.Error != "" {
				ttl = quotaFailTTL
			}
			if h.now().Sub(h.quotaAt) < ttl {
				h.quotaMu.Unlock()
				return *q, quotaErr(*q)
			}
		}
		if ch := h.quotaRun; ch != nil {
			h.quotaMu.Unlock()
			select {
			case <-ch:
				// 等到的就是一次新鲜的查询结果，强制刷新也不必再查
				force = false
				continue
			case <-ctx.Done():
				return agyapi.Quota{}, ctx.Err()
			}
		}
		ch := make(chan struct{})
		h.quotaRun = ch
		var prev []agyapi.QuotaGroup
		if h.quota != nil {
			prev = h.quota.Groups
		}
		h.quotaMu.Unlock()

		groups, err := h.fetchQuota(ctx)
		now := h.now()
		q := agyapi.Quota{Groups: groups, FetchedAt: now.UnixMilli()}
		if err != nil {
			q = agyapi.Quota{Groups: prev, FetchedAt: now.UnixMilli(), Error: err.Error()}
		}
		h.quotaMu.Lock()
		// 调用方取消导致的失败不进缓存
		if ctx.Err() == nil {
			h.quota, h.quotaAt = &q, now
		}
		h.quotaRun = nil
		close(ch)
		h.quotaMu.Unlock()
		return q, quotaErr(q)
	}
}

func quotaErr(q agyapi.Quota) error {
	if q.Error == "" {
		return nil
	}
	return errors.New(q.Error)
}

// fetchQuota 依次试两种命令，返回第一种成功解析出的结果；都失败时返回两者的原因。
func (h *Host) fetchQuota(ctx context.Context) ([]agyapi.QuotaGroup, error) {
	b, err := h.Binary()
	if err != nil {
		return nil, err
	}
	if b.Path == "" {
		return nil, errors.New("还没有安装 agy")
	}
	ctx, cancel := context.WithTimeout(ctx, quotaTimeout)
	defer cancel()
	dir := []string{"--gemini_dir", h.GeminiDir()}
	out, err := h.run(ctx, b.Path, append(dir, "usage", "--output-format", "json")...)
	groups, perr := parseUsage(out)
	if err == nil && perr == nil {
		return groups, nil
	}
	first := cmpErr(err, perr, out)
	secs := max(int(time.Until(deadline(ctx)).Seconds())-1, 1)
	out, err = h.run(ctx, b.Path, append(dir, "-p", "/usage", "--output-format", "json", "--print-timeout", strconv.Itoa(secs)+"s")...)
	groups, perr = parseUsage(out)
	if err == nil && perr == nil {
		return groups, nil
	}
	// 有的 agy 失败时退出码非 0 但仍打印了合法报告（例如部分额度读不到），能解析就用
	if perr == nil {
		return groups, nil
	}
	return nil, fmt.Errorf("agy usage：%v；agy -p /usage：%v", first, cmpErr(err, perr, out))
}

func deadline(ctx context.Context) time.Time {
	d, ok := ctx.Deadline()
	if !ok {
		return time.Now().Add(quotaTimeout)
	}
	return d
}

// cmpErr 挑出最能说明问题的原因：报告里 agy 自己说的话优先，其次是解析错误，再次是退出错误。
func cmpErr(runErr, parseErr error, out []byte) error {
	var re *reportError
	if errors.As(parseErr, &re) {
		return parseErr
	}
	if runErr != nil {
		if s := lastLine(string(out)); s != "" {
			return fmt.Errorf("%v：%s", runErr, clip(s, 400))
		}
		return runErr
	}
	return parseErr
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// Run 在与其它 agy 进程相同的沙箱里运行一次当前 agy 的子命令，返回 stdout 与 stderr 合起来的输出（至多 4 MiB，
// 同额度查询的上限）。供真机探针（internal/agy/live）取原始输出用；网关自己不调它。
func (h *Host) Run(ctx context.Context, args ...string) ([]byte, error) {
	b, err := h.Binary()
	if err != nil {
		return nil, err
	}
	if b.Path == "" {
		return nil, errors.New("还没有安装 agy")
	}
	return h.run(ctx, b.Path, args...)
}

// run 在沙箱里运行一次 agy 子命令，返回 stdout 与 stderr 合起来的输出（至多 quotaOutputMax）。
func (h *Host) run(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cmd, err := h.command(ctx, bin, args...)
	if err != nil {
		return nil, err
	}
	var out limitedBuffer
	out.max = quotaOutputMax
	cmd.Stdout, cmd.Stderr = &out, &out
	waited, err := childproc.StartKeepDescendants(cmd)
	if err != nil {
		return nil, err
	}
	err = <-waited
	if ctx.Err() != nil {
		return out.Bytes(), ctx.Err()
	}
	return out.Bytes(), err
}

// limitedBuffer 是超过 max 字节后丢弃其余写入的 bytes.Buffer（exec 的拷贝协程写、Wait 之后才读，不需要锁）。
type limitedBuffer struct {
	bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// reportError 是 agy 的报告本身说失败了（status 不是 SUCCESS）。
type reportError struct{ said string }

func (e *reportError) Error() string { return "agy 报告失败：" + e.said }

// usageReport 是 `/usage` 的 JSON 报告：{status: "SUCCESS", command: {name: "usage", data: {groups: […]}}}。
type usageReport struct {
	Status   string          `json:"status"`
	Error    json.RawMessage `json:"error"`
	Response json.RawMessage `json:"response"`
	Command  *struct {
		Name string `json:"name"`
		Data *struct {
			Groups []map[string]any `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// jsonObject 取输出里的 JSON 对象：整段是 JSON 就用整段，否则取第一个 `{` 到最后一个 `}`（agy 可能在前后打印日志行）。
func jsonObject(out []byte) []byte {
	t := bytes.TrimSpace(out)
	if json.Valid(t) {
		return t
	}
	i, j := bytes.IndexByte(t, '{'), bytes.LastIndexByte(t, '}')
	if i < 0 || j < i {
		return nil
	}
	return t[i : j+1]
}

// parseUsage 把 agy 的额度报告解析成额度组。报告说失败时返回 *reportError（带 agy 的原话）。
// 字段名兼容蛇形与驼峰两种写法（Magpie 的 usage.mjs）；剩余比例未知的桶不列出（未知既不是用完也不是满额）。
func parseUsage(out []byte) ([]agyapi.QuotaGroup, error) {
	raw := jsonObject(out)
	if raw == nil {
		return nil, errors.New("agy 的输出里没有 JSON 报告")
	}
	var r usageReport
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("agy 的额度报告不是合法 JSON：%w", err)
	}
	if r.Status != "" && r.Status != "SUCCESS" {
		said := cmpText(r.Error)
		if said == "" {
			said = cmpText(r.Response)
		}
		if said == "" {
			said = r.Status
		}
		return nil, &reportError{said: clip(said, 400)}
	}
	if r.Command == nil || r.Command.Data == nil || r.Command.Data.Groups == nil {
		return nil, errors.New("agy 的额度报告里没有 groups")
	}
	groups := make([]agyapi.QuotaGroup, 0, len(r.Command.Data.Groups))
	for _, g := range r.Command.Data.Groups {
		qg := agyapi.QuotaGroup{Name: text(g, "displayName", "display_name", "name"), Buckets: []agyapi.QuotaBucket{}}
		bs, _ := g["buckets"].([]any)
		for _, rb := range bs {
			b, ok := rb.(map[string]any)
			if !ok {
				continue
			}
			disabled, _ := b["disabled"].(bool)
			frac, known := fraction(b)
			if !known && !disabled {
				continue
			}
			qg.Buckets = append(qg.Buckets, agyapi.QuotaBucket{
				ID:                text(b, "bucketId", "bucket_id", "id"),
				Name:              text(b, "displayName", "display_name", "name"),
				Window:            text(b, "window"),
				RemainingFraction: frac,
				ResetTime:         resetTime(field(b, "resetTime", "reset_time")),
				Disabled:          disabled,
			})
		}
		groups = append(groups, qg)
	}
	return groups, nil
}

// cmpText 把报告里的 error / response 字段（字符串或对象）变成一行文字。
func cmpText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		if s := text(m, "message", "error", "detail"); s != "" {
			return s
		}
	}
	return string(raw)
}

// field 取 m 里第一个存在的键的值。
func field(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

// text 取 m 里第一个非空字符串键。
func text(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// fraction 取剩余比例：remainingFraction / remaining_fraction，或嵌在 remaining 里的同名字段；只认 [0,1] 内的数。
func fraction(b map[string]any) (float64, bool) {
	v := field(b, "remainingFraction", "remaining_fraction")
	if v == nil {
		if rem, ok := b["remaining"].(map[string]any); ok {
			v = field(rem, "remainingFraction", "remaining_fraction")
			if v == nil && rem["case"] == "remainingFraction" {
				v = rem["value"]
			}
		}
	}
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || f < 0 || f > 1 {
		return 0, false
	}
	return f, true
}

// isoTime 匹配 RFC 3339 一类的时刻文本。
var isoTime = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T`)

// resetTime 把重置时刻（Unix 秒或毫秒的数字或数字串、RFC 3339 文本）换成 Unix 毫秒；认不出为 0。
func resetTime(v any) int64 {
	var ms float64
	switch t := v.(type) {
	case float64:
		ms = t
	case string:
		s := strings.TrimSpace(t)
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			ms = f
		} else if isoTime.MatchString(s) {
			if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return ts.UnixMilli()
			}
			return 0
		} else {
			return 0
		}
	default:
		return 0
	}
	if ms < 1e11 {
		ms *= 1000
	}
	if ms <= 0 || ms > 253402300799999 || math.IsNaN(ms) {
		return 0
	}
	return int64(ms)
}
