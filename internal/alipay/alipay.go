// Package alipay 经支付宝官方的 alipay-bot CLI（@alipay/agent-payment 安装的「办公智能体支付」）开通 AI 钱包、在支付宝
// 收银台付款、查付款状态。CLI 在控制面本机以专用 HOME 运行：开通凭据只在那里，Bots 只能经宿主工具用它。
//
// CLI 的文本输出原样交回（对客文本按支付宝的约定逐字转达）；其中的 `MEDIA: <path>` 行是它写出的二维码图片，
// 取出字节、删掉文件，并从文本里去掉这一行。
package alipay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// runTimeout 是一次 CLI 调用的时限。
	runTimeout = 2 * time.Minute
	// outputMax 是读取 CLI 输出的上限（超出的丢弃）。
	outputMax = 256 << 10
	// imageMax 是一张二维码图片的上限。
	imageMax = 4 << 20
	// MediaDir 是 alipay-bot 写二维码的目录（CLI 写死在 /tmp/openclaw 下，不看 TMPDIR）；MEDIA 行只认这里的图片。
	MediaDir = "/tmp/openclaw/alipay-bot-cli/"
	// AgentName 是开通钱包时报给支付宝的智能体名：凭据在控制面本机、所有 Bot 共用一个钱包。
	AgentName = "Oryn"
)

// Output 是一次 CLI 调用的结果。
type Output struct {
	// Text 是去掉 MEDIA 行之后的输出原文（stdout；stdout 为空时用 stderr）。
	Text string
	// Images 是 MEDIA 行引用的图片，按出现顺序。
	Images []Image
	// Failed 为真表示 CLI 以非 0 退出（业务失败，Text 是它给的说明）。
	Failed bool
}

// Image 是 CLI 输出里的一张图片。
type Image struct {
	Name, Mime string
	Data       []byte
}

// Client 调用 alipay-bot。调用串行：CLI 的状态文件都在同一个 HOME 下。
type Client struct {
	bin, home string
	mu        sync.Mutex
}

// New 返回调用 bin（alipay-bot 的绝对路径）、以 home 为 HOME 的客户端；home 不存在时建成 0700。
func New(bin, home string) (*Client, error) {
	if !filepath.IsAbs(bin) || !filepath.IsAbs(home) {
		return nil, errors.New("alipay: bot_path 与 home 必须是绝对路径")
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	return &Client{bin: bin, home: home}, nil
}

// WalletStatus 查钱包是否已开通（check-wallet）。
func (c *Client) WalletStatus(ctx context.Context) (Output, error) {
	return c.run(ctx, "check-wallet")
}

// OpenWallet 申请开通或取回开通入口（apply-wallet）；code 非空时提交支付宝给的开通口令。
func (c *Client) OpenWallet(ctx context.Context, code string) (Output, error) {
	if code != "" {
		return c.run(ctx, "apply-wallet", "--code="+code)
	}
	return c.run(ctx, "apply-wallet", "--agent-name="+AgentName)
}

// BindWallet 用开通过程中支付宝给的 6 位授权码完成绑定（bind-wallet）。
func (c *Client) BindWallet(ctx context.Context, code string) (Output, error) {
	return c.run(ctx, "bind-wallet", "--code="+code)
}

// ManageWallet 取支付宝里管理、关闭 AI 付的入口（close-wallet；不删本地凭据）。
func (c *Client) ManageWallet(ctx context.Context) (Output, error) {
	return c.run(ctx, "close-wallet")
}

// Pay 提交一笔收银台付款（submit-payment）：sessionID 是发起的对话，link 是收银台链接或订单串，summary 是付款意图。
func (c *Client) Pay(ctx context.Context, sessionID, link, summary string) (Output, error) {
	return c.run(ctx, "submit-payment", "--session-id="+sessionID, "--payment-link="+link, "--intent-summary="+summary)
}

// PaymentStatus 查一笔付款（query-payment-status）：有订单号或查询单号时按号查，否则按付款结果里的「支付方式」链接查。
func (c *Client) PaymentStatus(ctx context.Context, orderNo, link string) (Output, error) {
	if orderNo != "" {
		return c.run(ctx, "query-payment-status", "--out-shake-no="+orderNo)
	}
	return c.run(ctx, "query-payment-status", "--launch-url="+link)
}

// run 以专用 HOME 运行一次 CLI。参数一律写成 --flag=value，值以 - 开头也不会被当成选项。环境只给 HOME、PATH 与 LANG：
// 不继承控制面的 AIPAY_* 等变量。
func (c *Client) run(ctx context.Context, args ...string) (Output, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.bin, args...)
	cmd.Dir = c.home
	cmd.Env = []string{
		"HOME=" + c.home,
		"PATH=" + filepath.Join(c.home, ".local", "bin") + ":/usr/local/bin:/usr/bin:/bin",
		"LANG=C.UTF-8",
	}
	var stdout, stderr capped
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return Output{}, fmt.Errorf("alipay-bot %s 超过 %s 没有结束", args[0], runTimeout)
	}
	var exitErr *exec.ExitError
	failed := errors.As(err, &exitErr)
	if err != nil && !failed {
		return Output{}, fmt.Errorf("运行 alipay-bot 失败：%w", err)
	}
	text := stdout.String()
	if strings.TrimSpace(text) == "" {
		text = stderr.String()
	}
	out := parse(text)
	out.Failed = failed
	return out, nil
}

// parse 整理 CLI 的文本输出：去掉 ANSI 转义序列与终端字符画二维码（整行只有空白与方块字符），连续空行并成一行；
// 取出 MEDIA 行引用的图片（读字节后删掉文件）并去掉这些行。不在 MediaDir 下、不是 png / jpeg、不是普通文件或超过
// imageMax 的引用只去掉，不读。
func parse(text string) Output {
	var out Output
	var kept []string
	for _, line := range strings.Split(ansiEscape.ReplaceAllString(text, ""), "\n") {
		line = strings.TrimRight(line, " \t\r")
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "MEDIA:"); ok {
			if img, ok := readMedia(strings.TrimSpace(rest)); ok {
				out.Images = append(out.Images, img)
			}
			continue
		}
		if strings.Trim(line, qrArt) == "" {
			if len(kept) > 0 && kept[len(kept)-1] != "" {
				kept = append(kept, "")
			}
			continue
		}
		kept = append(kept, line)
	}
	out.Text = strings.TrimSpace(strings.Join(kept, "\n"))
	return out
}

// ansiEscape 匹配 ANSI 转义序列（CSI 与两字节的 ESC 序列）。
var ansiEscape = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|[@-Z\\-_])`)

// qrArt 是终端字符画二维码用的字符（含空白）：一行只由它们组成时按空行处理。
const qrArt = " \t\u00a0\u3000█▀▄▌▐░▒▓■"

func readMedia(p string) (Image, bool) {
	if filepath.Clean(p) != p || !strings.HasPrefix(p, MediaDir) {
		return Image{}, false
	}
	var mime string
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png":
		mime = "image/png"
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	default:
		return Image{}, false
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > imageMax {
		return Image{}, false
	}
	data, err := os.ReadFile(p)
	_ = os.Remove(p)
	if err != nil {
		return Image{}, false
	}
	return Image{Name: filepath.Base(p), Mime: mime, Data: data}, true
}

// capped 是只留前 outputMax 字节的缓冲。
type capped struct{ bytes.Buffer }

func (b *capped) Write(p []byte) (int, error) {
	if room := outputMax - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
