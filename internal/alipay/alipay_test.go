package alipay

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBot 写一个假的 alipay-bot：把参数（每个一行）与 HOME、AIPAY_LEAK 写进 $HOME/args，再输出 script 的内容。
func fakeBot(t *testing.T, script string) (*Client, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "alipay-bot")
	body := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > \"$HOME/args\"\n" +
		"printf 'HOME=%s\\nLEAK=%s\\n' \"$HOME\" \"$AIPAY_LEAK\" > \"$HOME/env\"\n" + script
	require.NoError(t, os.WriteFile(bin, []byte(body), 0o755))
	home := filepath.Join(dir, "home")
	c, err := New(bin, home)
	require.NoError(t, err)
	return c, home
}

func readLines(t *testing.T, p string) []string {
	t.Helper()
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// 参数一律写成 --flag=value（值以 - 开头也不会变成选项）；HOME 是专用目录，控制面的环境变量不传下去。
func TestRunArgsAndEnv(t *testing.T) {
	t.Setenv("AIPAY_LEAK", "secret")
	c, home := fakeBot(t, "echo ok\n")
	ctx := context.Background()

	out, err := c.Pay(ctx, "T-1", "--help", "服务内容：咖啡，支付金额：¥18")
	require.NoError(t, err)
	assert.Equal(t, "ok", out.Text)
	assert.False(t, out.Failed)
	assert.Equal(t, []string{"submit-payment", "--session-id=T-1", "--payment-link=--help", "--intent-summary=服务内容：咖啡，支付金额：¥18"}, readLines(t, filepath.Join(home, "args")))
	assert.Equal(t, []string{"HOME=" + home, "LEAK="}, readLines(t, filepath.Join(home, "env")))

	for _, tc := range []struct {
		run  func() (Output, error)
		want []string
	}{
		{func() (Output, error) { return c.WalletStatus(ctx) }, []string{"check-wallet"}},
		{func() (Output, error) { return c.OpenWallet(ctx, "") }, []string{"apply-wallet", "--agent-name=Oryn"}},
		{func() (Output, error) { return c.OpenWallet(ctx, "tok") }, []string{"apply-wallet", "--code=tok"}},
		{func() (Output, error) { return c.BindWallet(ctx, "123456") }, []string{"bind-wallet", "--code=123456"}},
		{func() (Output, error) { return c.ManageWallet(ctx) }, []string{"close-wallet"}},
		{func() (Output, error) { return c.PaymentStatus(ctx, "2026", "") }, []string{"query-payment-status", "--out-shake-no=2026"}},
		{func() (Output, error) { return c.PaymentStatus(ctx, "", "https://x") }, []string{"query-payment-status", "--launch-url=https://x"}},
	} {
		_, err := tc.run()
		require.NoError(t, err)
		assert.Equal(t, tc.want, readLines(t, filepath.Join(home, "args")))
	}
}

// 非 0 退出是业务失败：说明照样交回；stdout 为空时用 stderr。
func TestRunFailed(t *testing.T) {
	c, _ := fakeBot(t, "echo '订单已关闭' >&2\nexit 3\n")
	out, err := c.WalletStatus(context.Background())
	require.NoError(t, err)
	assert.True(t, out.Failed)
	assert.Equal(t, "订单已关闭", out.Text)

	c, _ = fakeBot(t, "")
	c.bin = filepath.Join(t.TempDir(), "missing")
	_, err = c.WalletStatus(context.Background())
	assert.Error(t, err, "CLI 不存在是错误，不是业务失败")
}

// MEDIA 行：MediaDir 下的 png 读出字节并删掉文件；别处的路径、不认的扩展名、带 .. 的路径只去掉行，不读不删。
func TestMediaLines(t *testing.T) {
	require.NoError(t, os.MkdirAll(MediaDir, 0o755))
	qr := filepath.Join(MediaDir, "oryn-test-"+filepath.Base(t.TempDir())+".png")
	require.NoError(t, os.WriteFile(qr, []byte("\x89PNG qr"), 0o600))
	t.Cleanup(func() { _ = os.Remove(qr) })
	outside := filepath.Join(t.TempDir(), "x.png")
	require.NoError(t, os.WriteFile(outside, []byte("other"), 0o600))
	txt := filepath.Join(MediaDir, "oryn-test-"+filepath.Base(t.TempDir())+".txt")
	require.NoError(t, os.WriteFile(txt, []byte("t"), 0o600))
	t.Cleanup(func() { _ = os.Remove(txt) })

	out := parse("请扫码\nMEDIA: " + qr + "\n[链接](<https://u.alipay.cn/x>)\nMEDIA: " + outside +
		"\nMEDIA: " + txt + "\nMEDIA: " + MediaDir + "../escape.png\n")
	assert.Equal(t, "请扫码\n[链接](<https://u.alipay.cn/x>)", out.Text)
	require.Len(t, out.Images, 1)
	assert.Equal(t, Image{Name: filepath.Base(qr), Mime: "image/png", Data: []byte("\x89PNG qr")}, out.Images[0])
	assert.NoFileExists(t, qr, "读完删掉")
	assert.FileExists(t, outside)
	assert.FileExists(t, txt)
}

// 终端字符画二维码（ANSI 背景色的空格行、方块字符行）与转义序列都去掉，连续空行并成一行，正文与 Markdown 原样留下。
func TestTerminalArtStripped(t *testing.T) {
	art := strings.Repeat("\x1b[47m  \x1b[40m  \x1b[0m", 20) + "\n" + strings.Repeat("█▀▄ ", 20) + "\n"
	out := parse("**✓ 支付待确认**\n**订单金额**：**¥0.01**\n\n- 电脑端：[点击此处](<https://u.alipay.cn/x>)\n\n请使用支付宝扫描下方二维码完成支付：\n\n" +
		strings.Repeat(art, 10) + "\n\x1b[32m正在处理中\x1b[0m\n")
	assert.Equal(t, "**✓ 支付待确认**\n**订单金额**：**¥0.01**\n\n- 电脑端：[点击此处](<https://u.alipay.cn/x>)\n\n请使用支付宝扫描下方二维码完成支付：\n\n正在处理中", out.Text)
}
