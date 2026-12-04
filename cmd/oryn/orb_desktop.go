package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// `oryn orb desktop …`：orb 内经 orbd 本地控制口查看桌面状态、启停桌面上的浏览器（M8）。
// 退出码：0 成功；1 未就绪、桌面未启用或启动失败；2 调用错误（不在 orb 内、orbd 不可达等）。

const (
	exitDesktopOK     = 0
	exitDesktopFailed = 1
	exitDesktopUsage  = 2
)

var orbDesktopCmd = &cobra.Command{
	Use:   "desktop",
	Short: "orb 内：查看桌面状态、启停桌面上的浏览器",
}

var orbDesktopStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "显示桌面状态（显示、浏览器、CDP 地址、Profile）",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		asJSON, _ := cmd.Flags().GetBool("json")
		exitIfNot0(desktopStatus(cmd.Context(), asJSON, os.Stdout, os.Stderr))
	},
}

var orbDesktopBrowserCmd = &cobra.Command{
	Use:   "browser",
	Short: "启停桌面上的浏览器",
}

var orbDesktopBrowserStartCmd = &cobra.Command{
	Use:   "start",
	Short: "启动浏览器并等到 DevTools 就绪（至多 30 秒）",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		exitIfNot0(desktopBrowser(cmd.Context(), true, os.Stdout, os.Stderr))
	},
}

var orbDesktopBrowserStopCmd = &cobra.Command{
	Use:   "stop",
	Short: "关闭浏览器",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		exitIfNot0(desktopBrowser(cmd.Context(), false, os.Stdout, os.Stderr))
	},
}

// desktopCallErr 打印控制口错误并给出退出码：orbd 明确拒绝（未就绪、未启用、启动失败）为 1，其余为 2。
func desktopCallErr(err error, stderr io.Writer) int {
	fmt.Fprintln(stderr, "oryn:", err)
	var e *orbsock.Error
	if errors.As(err, &e) && e.Code != orbsock.CodeInvalidParams && e.Code != orbsock.CodeMethodNotFound {
		return exitDesktopFailed
	}
	return exitDesktopUsage
}

func desktopStatus(ctx context.Context, asJSON bool, stdout, stderr io.Writer) int {
	var res orbsock.DesktopResult
	if err := sockCall(ctx, orbsock.MethodDesktopStatus, nil, &res, nil); err != nil {
		return desktopCallErr(err, stderr)
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			fmt.Fprintln(stderr, "oryn:", err)
			return exitDesktopUsage
		}
		return exitDesktopOK
	}
	ready := "not ready"
	if res.State.DisplayReady {
		ready = "ready"
	}
	profile := "none"
	if res.ProfileName != "" {
		profile = res.ProfileName
	}
	fmt.Fprintf(stdout, "display %s %s\nbrowser %s\ncdp %s\nprofile %s\ncontrol %s\nproxy %s\n", res.Display, ready, res.State.Browser, res.CDPURL, profile,
		controlLine(res.State.Control), proxyLine(res.State.Proxy))
	return exitDesktopOK
}

// proxyLine 是桌面 Chromium 出口的一行描述（M36）：`direct`、`<代理名> (via profile|override)`、`unconfigured`（还没收到
// 控制面的下发，浏览器连不上网）、`unsupported`（orbd 没有出口转发器）；转发器记着最近一次出口失败时追加
// ` error <code>: <message> (<RFC3339 时间>)`。
func proxyLine(st *apigen.OrbDesktopProxyState) string {
	if st == nil {
		return "unsupported"
	}
	s := string(st.Mode)
	if st.Mode == apigen.OrbDesktopProxyModeProxy {
		s = "(deleted proxy)"
		if st.ProxyName != nil && *st.ProxyName != "" {
			s = *st.ProxyName
		}
		if st.Source != nil {
			s += " (via " + string(*st.Source) + ")"
		}
	}
	if e := st.Error; e != nil {
		s += fmt.Sprintf(" error %s: %s (%s)", e.Code, e.Message, time.UnixMilli(e.At).UTC().Format(time.RFC3339))
	}
	return s
}

// controlLine 是桌面控制状态的一行描述：`idle` / `agent` / `user` / `ask <事项>: <原因>`；
// 用户在 ask 期间同时持有控制时追加 `(user holds control)`。旧 orbd 不上报时按 idle。
func controlLine(c *apigen.OrbDesktopControl) string {
	if c == nil {
		return string(apigen.OrbDesktopControlStateIdle)
	}
	s := string(c.State)
	if c.Ask != nil {
		s += fmt.Sprintf(" %s: %s", c.Ask.Kind, c.Ask.Reason)
		if c.UserHeld {
			s += " (user holds control)"
		}
	}
	return s
}

func desktopBrowser(ctx context.Context, start bool, stdout, stderr io.Writer) int {
	method := orbsock.MethodDesktopBrowserStop
	if start {
		method = orbsock.MethodDesktopBrowserStart
	}
	var res orbsock.DesktopResult
	if err := sockCall(ctx, method, nil, &res, nil); err != nil {
		return desktopCallErr(err, stderr)
	}
	fmt.Fprintf(stdout, "browser %s\n", res.State.Browser)
	if start && res.State.Browser != "running" {
		return exitDesktopFailed
	}
	return exitDesktopOK
}

func init() {
	orbDesktopStatusCmd.Flags().Bool("json", false, "输出 JSON")
	orbDesktopBrowserCmd.AddCommand(orbDesktopBrowserStartCmd, orbDesktopBrowserStopCmd)
	orbDesktopCmd.AddCommand(orbDesktopStatusCmd, orbDesktopBrowserCmd)
}
