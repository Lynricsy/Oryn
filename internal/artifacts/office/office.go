// Package office 是 Office 引擎（WOPI 客户端；参考实现 Collabora Online）的客户端（M32）：读 discovery 的 action 表与
// proof-key、读引擎能力、调用转换接口。会话、占用与 WOPI 端点在 artifacts 包里（它们要直接用内容存储与写入路径）。
//
// 协议核实结论（collabora/code 26.04.6.2，2026-11-27 实测；计划步骤 9）：
//
//   - PutFile 带 X-COOL-WOPI-IsAutosave / X-COOL-WOPI-IsExitSave：显式 Action_Save 两者都为 false；空闲自动保存
//     （idlesave 30 秒）IsAutosave=true；移除 iframe 时做一次退出保存，IsExitSave=true，随后 UNLOCK。另带
//     X-COOL-WOPI-IsModifiedByUser 与 X-COOL-WOPI-Timestamp（上一次 CheckFileInfo / PutFile 回的 LastModifiedTime）。
//     因此不需要单独的「提交」端点：自动保存只更新工作副本，显式保存与退出保存才落版本。
//   - CheckFileInfo 声明 SupportsLocks 时，引擎加载后 LOCK（锁串形如 cool-lock<hex>），PutFile 带 X-WOPI-Lock，退出后 UNLOCK。
//   - 默认镜像不发 X-WOPI-Proof：没有 /etc/coolwsd/proof_key，discovery 里也没有 proof-key 元素。discovery 没有
//     proof-key 时跳过验签（记一次日志）；有 proof-key 时必须验签。
//   - POST <internal_url>/cool/convert-to/<fmt>（multipart 字段 data）可用：docx→pdf、docx→doc、doc→docx 都回 200；
//     /hosting/capabilities 的 convert-to.available 报告是否可用。
//   - 浏览器侧 postMessage：App_LoadingStatus（Status 为 Initialized / Frame_Ready / Document_Loaded）、
//     Action_Save → Action_Save_Resp {success}、Action_Paste {Mimetype, Data}、Doc_ModifiedStatus、Doc_LastModifiedTime；
//     宿主回 Host_PostmessageReady。
//   - 宏默认不执行（coolwsd.xml 的 security.enable_macros_execution 缺省 false）。
//   - discovery 的 edit urlsrc 形如 http://<engine>/browser/<hash>/cool.html?，主机是引擎自己认为的地址，
//     拼给浏览器时要换成 artifacts.office.url。
package office

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DiscoveryTTL 是 discovery 与能力的缓存时长；FailTTL 是失败结果的缓存时长（引擎不可用时不每次都去等超时）。
const (
	DiscoveryTTL = 10 * time.Minute
	FailTTL      = 30 * time.Second
	// probeTimeout 是读 discovery 与能力的超时。
	probeTimeout = 10 * time.Second
	// maxDiscoveryBytes 是 discovery 与能力响应体的上限。
	maxDiscoveryBytes = 4 << 20
)

// 转换的缺省预算（Config 里对应字段为零时使用）。引擎可能与控制面共置且不设容器资源上限，一次转换会占满一个
// 引擎 worker 的 CPU 与内存；不设闸门时并发导入 / 导出会无限叠加，所以控制面这一侧先限住。
const (
	// DefaultConvertSlots 是同时在途的转换数。
	DefaultConvertSlots = 2
	// DefaultConvertQueue 是名额满时最多排队等待的请求数；再多直接拒绝，不让请求 goroutine 无限堆积。
	DefaultConvertQueue = 4
	// DefaultConvertQueueWait 是排队等名额的最长时间（同时跟随调用方 ctx）。
	DefaultConvertQueueWait = 10 * time.Second
	// DefaultConvertTimeout 是一次转换的总期限：从发请求到读完响应体。
	DefaultConvertTimeout = 5 * time.Minute
	// DefaultMaxOutputBytes 是转换结果的字节上限（与 artifacts 的 Office 单文件上限同量级）。调用方把结果落到
	// 临时文件，所以它同时是单次转换的临时盘预算；全局临时盘占用不超过 名额 × 上限。
	DefaultMaxOutputBytes = 256 << 20
)

var (
	// ErrBusy 表示转换名额已满且排队已满或等待超时。
	ErrBusy = errors.New("office: 引擎转换繁忙，请稍后再试")
	// ErrOutputTooLarge 表示转换结果超过字节上限（读到上限 + 1 字节即中止）。
	ErrOutputTooLarge = errors.New("office: 引擎的转换结果超过上限")
)

// Config 是引擎客户端的配置。URL 是浏览器访问引擎的地址，InternalURL 是控制面访问引擎的地址（空 = 同 URL）；
// 两者都不带结尾斜杠。Client 为空用不带总超时的默认客户端（转换的期限由 ConvertTimeout 单独控制）；Now 为空用 time.Now。
// Convert* 与 MaxOutputBytes 为零时取对应的 Default* 值。
type Config struct {
	URL, InternalURL string
	Client           *http.Client
	Now              func() time.Time

	ConvertSlots     int
	ConvertQueue     int
	ConvertQueueWait time.Duration
	ConvertTimeout   time.Duration
	MaxOutputBytes   int64
}

// Engine 是一个 Office 引擎。
type Engine struct {
	url, internal string
	client        *http.Client
	now           func() time.Time

	mu      sync.Mutex
	disc    cached[*Discovery]
	caps    cached[Capabilities]
	discFil sync.Mutex // 串行化 discovery 的拉取（同一时刻只有一个请求打到引擎）
	capsFil sync.Mutex

	// slots 是转换名额（带缓冲通道当信号量）；waiting 是正在排队的请求数，上限 queue。
	slots     chan struct{}
	waiting   atomic.Int32
	queue     int32
	queueWait time.Duration
	timeout   time.Duration
	maxOutput int64
}

type cached[T any] struct {
	v   T
	err error
	at  time.Time
	ok  bool
}

// New 创建引擎客户端。
func New(cfg Config) *Engine {
	internal := cfg.InternalURL
	if internal == "" {
		internal = cfg.URL
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	e := &Engine{url: strings.TrimRight(cfg.URL, "/"), internal: strings.TrimRight(internal, "/"), client: client, now: now,
		queueWait: orDefault(cfg.ConvertQueueWait, DefaultConvertQueueWait),
		timeout:   orDefault(cfg.ConvertTimeout, DefaultConvertTimeout),
		maxOutput: orDefault(cfg.MaxOutputBytes, DefaultMaxOutputBytes),
		queue:     int32(orDefault(cfg.ConvertQueue, DefaultConvertQueue)),
	}
	e.slots = make(chan struct{}, orDefault(cfg.ConvertSlots, DefaultConvertSlots))
	return e
}

func orDefault[T int | int64 | time.Duration](v, def T) T {
	if v <= 0 {
		return def
	}
	return v
}

// URL 返回浏览器访问引擎的地址（不带结尾斜杠）。
func (e *Engine) URL() string { return e.url }

// Discovery 是 /hosting/discovery 的解析结果。
type Discovery struct {
	// actions 是 扩展名 → action 名 → urlsrc（已去掉 <…> 占位）。
	actions map[string]map[string]string
	// Proof 是验签公钥；nil = discovery 没有 proof-key（引擎不发 X-WOPI-Proof）。
	Proof *ProofKeys
}

// Action 返回扩展名 ext（不带点，小写）的 action（如 edit）的 urlsrc。
func (d *Discovery) Action(ext, action string) (string, bool) {
	u, ok := d.actions[ext][action]
	return u, ok
}

type xmlDiscovery struct {
	Zones []struct {
		Apps []struct {
			Actions []struct {
				Name   string `xml:"name,attr"`
				Ext    string `xml:"ext,attr"`
				URLSrc string `xml:"urlsrc,attr"`
			} `xml:"action"`
		} `xml:"app"`
	} `xml:"net-zone"`
	ProofKey *struct {
		Modulus     string `xml:"modulus,attr"`
		Exponent    string `xml:"exponent,attr"`
		OldModulus  string `xml:"oldmodulus,attr"`
		OldExponent string `xml:"oldexponent,attr"`
	} `xml:"proof-key"`
}

// placeholderRe 匹配 urlsrc 里 WOPI 约定的可选参数占位（如 <ui=UI_LLCC&>）。
var placeholderRe = regexp.MustCompile(`<[^>]*>`)

// ParseDiscovery 解析 discovery XML。没有任何 action 视为错误。
func ParseDiscovery(r io.Reader) (*Discovery, error) {
	var x xmlDiscovery
	if err := xml.NewDecoder(r).Decode(&x); err != nil {
		return nil, fmt.Errorf("解析 discovery 失败：%w", err)
	}
	d := &Discovery{actions: map[string]map[string]string{}}
	for _, z := range x.Zones {
		for _, app := range z.Apps {
			for _, a := range app.Actions {
				ext := strings.ToLower(a.Ext)
				if ext == "" || a.Name == "" || a.URLSrc == "" {
					continue
				}
				if d.actions[ext] == nil {
					d.actions[ext] = map[string]string{}
				}
				if _, dup := d.actions[ext][a.Name]; !dup {
					d.actions[ext][a.Name] = placeholderRe.ReplaceAllString(a.URLSrc, "")
				}
			}
		}
	}
	if len(d.actions) == 0 {
		return nil, errors.New("discovery 里没有任何 action")
	}
	if pk := x.ProofKey; pk != nil && pk.Modulus != "" {
		keys, err := parseProofKeys(pk.Modulus, pk.Exponent, pk.OldModulus, pk.OldExponent)
		if err != nil {
			return nil, err
		}
		d.Proof = keys
	}
	return d, nil
}

// Discover 返回引擎的 discovery（成功缓存 DiscoveryTTL，失败缓存 FailTTL）。
func (e *Engine) Discover(ctx context.Context) (*Discovery, error) {
	return load(e, &e.discFil, &e.disc, func() (*Discovery, error) {
		body, err := e.get(ctx, "/hosting/discovery")
		if err != nil {
			return nil, err
		}
		defer body.Close()
		return ParseDiscovery(io.LimitReader(body, maxDiscoveryBytes))
	})
}

// Capabilities 是 /hosting/capabilities 里用到的部分。
type Capabilities struct {
	// Convert 报告 convert-to 是否可用。
	Convert bool
	// Product 是产品名与版本（日志与原因文案用）。
	Product string
}

// Capabilities 返回引擎能力（缓存规则同 Discover）。
func (e *Engine) Capabilities(ctx context.Context) (Capabilities, error) {
	return load(e, &e.capsFil, &e.caps, func() (Capabilities, error) {
		body, err := e.get(ctx, "/hosting/capabilities")
		if err != nil {
			return Capabilities{}, err
		}
		defer body.Close()
		var x struct {
			ConvertTo struct {
				Available bool `json:"available"`
			} `json:"convert-to"`
			ProductName    string `json:"productName"`
			ProductVersion string `json:"productVersion"`
		}
		if err := json.NewDecoder(io.LimitReader(body, maxDiscoveryBytes)).Decode(&x); err != nil {
			return Capabilities{}, fmt.Errorf("解析 capabilities 失败：%w", err)
		}
		return Capabilities{Convert: x.ConvertTo.Available, Product: strings.TrimSpace(x.ProductName + " " + x.ProductVersion)}, nil
	})
}

// get 以 probeTimeout 取引擎的一个只读端点。
func (e *Engine) get(ctx context.Context, path string) (io.ReadCloser, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.internal+path, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("访问 Office 引擎 %s 失败：%w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("访问 Office 引擎 %s 回 HTTP %d", path, resp.StatusCode)
	}
	return cancelOnClose{resp.Body, cancel}, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

// ConvertError 是引擎拒绝转换时的错误（Reason 是引擎回的文本，截到 500 字节）。
type ConvertError struct {
	Status int
	Reason string
}

func (e *ConvertError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("Office 引擎转换失败（HTTP %d）", e.Status)
	}
	return fmt.Sprintf("Office 引擎转换失败（HTTP %d）：%s", e.Status, e.Reason)
}

// load 取缓存；过期时由 fill 串行化地重新拉取一次。
func load[T any](e *Engine, fill *sync.Mutex, c *cached[T], fetch func() (T, error)) (T, error) {
	fresh := func() (cached[T], bool) {
		e.mu.Lock()
		defer e.mu.Unlock()
		ttl := DiscoveryTTL
		if c.err != nil {
			ttl = FailTTL
		}
		return *c, c.ok && e.now().Sub(c.at) < ttl
	}
	if got, ok := fresh(); ok {
		return got.v, got.err
	}
	fill.Lock()
	defer fill.Unlock()
	if got, ok := fresh(); ok {
		return got.v, got.err
	}
	v, err := fetch()
	e.mu.Lock()
	*c = cached[T]{v: v, err: err, at: e.now(), ok: true}
	e.mu.Unlock()
	return v, err
}

var formatRe = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// Convert 把 r（文件名 name，引擎据扩展名识别格式）交给引擎转成 format（如 pdf、docx），流式返回结果；调用方必须
// 关闭返回值。请求体经管道流式发送，不在内存里攒整个文件。
//
// 资源预算：先取转换名额（满时最多 queue 个请求排队、各等 queueWait 并跟随 ctx，仍拿不到回 ErrBusy）；名额与总期限
// timeout 覆盖整个转换，直到返回值被关闭（含读响应体）；结果读过 maxOutput 字节即回 ErrOutputTooLarge。
// 关闭时先取消请求、关掉响应体，再等发送请求体的 goroutine 退出（此后不再读 r），最后才释放名额，所以名额
// 只在我方的 HTTP 调用真正结束后才空出来。
//
// 名额只能约束我方：取消会断开连接，但引擎（Collabora）收到断开后是否立即停止转换，本仓库里无法证明；
// 引擎侧可能仍在算的工作不计入名额，要靠引擎自身的并发与超时配置兜底。
func (e *Engine) Convert(ctx context.Context, r io.Reader, name, format string) (io.ReadCloser, error) {
	if !formatRe.MatchString(format) {
		return nil, fmt.Errorf("不支持的目标格式 %q", format)
	}
	if err := e.acquire(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		part, err := mw.CreateFormFile("data", name)
		if err == nil {
			_, err = io.Copy(part, r)
		}
		if err == nil {
			err = mw.Close()
		}
		_ = pw.CloseWithError(err)
	}()
	c := &convertBody{ctx: ctx, left: e.maxOutput, finish: func() {
		cancel()
		_ = pr.CloseWithError(errConvertDone)
		<-sent
		<-e.slots
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.internal+"/cool/convert-to/"+url.PathEscape(format), pr)
	if err != nil {
		c.finish()
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := e.client.Do(req)
	if err != nil {
		c.finish()
		return nil, fmt.Errorf("访问 Office 引擎失败：%w", err)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		_ = resp.Body.Close()
		c.finish()
		return nil, &ConvertError{Status: resp.StatusCode, Reason: strings.TrimSpace(string(b))}
	}
	c.body = resp.Body
	return c, nil
}

// errConvertDone 用来在转换结束时关掉请求体管道，让发送 goroutine 退出。
var errConvertDone = errors.New("office: 转换已结束")

// acquire 取一个转换名额：有空位立即拿到；否则在排队人数未满时排队，等到名额、ctx 结束或 queueWait 到期。
func (e *Engine) acquire(ctx context.Context) error {
	select {
	case e.slots <- struct{}{}:
		return nil
	default:
	}
	if e.waiting.Add(1) > e.queue {
		e.waiting.Add(-1)
		slog.Warn("office: 转换名额与排队都已满，拒绝转换", "slots", cap(e.slots), "queue", e.queue)
		return ErrBusy
	}
	defer e.waiting.Add(-1)
	t := time.NewTimer(e.queueWait)
	defer t.Stop()
	select {
	case e.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		slog.Warn("office: 等待转换名额超时，拒绝转换", "slots", cap(e.slots), "wait", e.queueWait)
		return ErrBusy
	}
}

// convertBody 是转换结果：限制读出的字节数，关闭时结束请求并释放名额（只做一次）。
type convertBody struct {
	ctx    context.Context
	body   io.ReadCloser
	left   int64 // 还允许读出的字节数；小于 0 表示已超限
	once   sync.Once
	finish func()
}

func (c *convertBody) Read(p []byte) (int, error) {
	if c.left < 0 {
		return 0, ErrOutputTooLarge
	}
	// 最多多读 1 字节：读到它就说明超限，不必读完整个响应
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.body.Read(p)
	if c.left -= int64(n); c.left < 0 {
		return 0, ErrOutputTooLarge
	}
	if err != nil && !errors.Is(err, io.EOF) && c.ctx.Err() != nil {
		// 期限到或调用方取消时，传输层的错误文本不统一；换成 ctx 的错误，调用方才能据此区分超时
		return n, fmt.Errorf("读取 Office 引擎的转换结果中断：%w", c.ctx.Err())
	}
	return n, err
}

func (c *convertBody) Close() error {
	var err error
	c.once.Do(func() {
		err = c.body.Close()
		c.finish()
	})
	return err
}
