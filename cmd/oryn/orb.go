package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

var orbCmd = &cobra.Command{
	Use:   "orb",
	Short: "管理 orb（列表、详情、冻结 / 停机、唤醒、删除、热换、资源采样）",
}

var orbLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "列出 orb",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		q := url.Values{}
		if s, _ := cmd.Flags().GetString("state"); s != "" {
			q.Set("state", s)
		}
		if all, _ := cmd.Flags().GetBool("all"); all {
			q.Set("includeDeleted", "true")
		}
		path := "/api/v1/orbs"
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
		var list apigen.OrbList
		if err := c.do(cmd.Context(), "GET", path, nil, &list); err != nil {
			return err
		}
		if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
			return printJSON(list)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSTATE\tPROVIDER\tTYPE\tTHREADS\tCHANGED")
		for _, o := range list.Orbs {
			prov := o.ProviderID
			if o.ProviderName != nil {
				prov = *o.ProviderName
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", o.ID, o.State, prov, o.Type, len(o.ThreadIds),
				time.UnixMilli(o.StateChangedAt).Local().Format(time.DateTime))
		}
		return tw.Flush()
	},
}

var orbShowCmd = &cobra.Command{
	Use:   "show <orb-id>",
	Short: "显示 orb 详情（JSON）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return orbRequest(cmd, "GET", "/api/v1/orbs/"+url.PathEscape(args[0]), nil)
	},
}

var orbPauseCmd = &cobra.Command{
	Use:   "pause <orb-id>",
	Short: "冻结（--mode freeze，默认）或停机（--mode stop）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		mode, _ := cmd.Flags().GetString("mode")
		return orbRequest(cmd, "POST", "/api/v1/orbs/"+url.PathEscape(args[0])+"/pause", apigen.OrbPauseRequest{Mode: apigen.PauseMode(mode)})
	},
}

var orbResumeCmd = &cobra.Command{
	Use:   "resume <orb-id>",
	Short: "唤醒 orb",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return orbRequest(cmd, "POST", "/api/v1/orbs/"+url.PathEscape(args[0])+"/resume", nil)
	},
}

var orbRmCmd = &cobra.Command{
	Use:   "rm <orb-id>",
	Short: "删除 orb（其线程保留条目）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return orbRequest(cmd, "DELETE", "/api/v1/orbs/"+url.PathEscape(args[0]), nil)
	},
}

var orbMetricsCmd = &cobra.Command{
	Use:   "metrics <orb-id>",
	Short: "显示 orb 资源采样",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		q := url.Values{}
		if since, _ := cmd.Flags().GetDuration("since"); since > 0 {
			q.Set("from", strconv.FormatInt(time.Now().Add(-since).UnixMilli(), 10))
		}
		if step, _ := cmd.Flags().GetInt("step"); step > 0 {
			q.Set("step", strconv.Itoa(step))
		}
		path := "/api/v1/orbs/" + url.PathEscape(args[0]) + "/metrics"
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
		var m apigen.OrbMetrics
		if err := c.do(cmd.Context(), "GET", path, nil, &m); err != nil {
			return err
		}
		if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
			return printJSON(m)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "TIME\tCPU%\tMEM MB\tLIMIT MB\tDISK MB\tRX\tTX")
		for _, s := range m.Samples {
			fmt.Fprintf(tw, "%s\t%.1f\t%.0f\t%.0f\t%.0f\t%d\t%d\n", time.UnixMilli(s.TS).Local().Format(time.DateTime),
				s.CPUPct, s.MemUsedMB, s.MemLimitMB, s.DiskUsedMB, s.NetRxBytes, s.NetTxBytes)
		}
		return tw.Flush()
	},
}

// orbRequest 发送请求并以 JSON 打印返回的 orb。
func orbRequest(cmd *cobra.Command, method, path string, body any) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var o apigen.Orb
	if err := c.do(cmd.Context(), method, path, body, &o); err != nil {
		return err
	}
	return printJSON(o)
}

// newOrbSwapCmd 构造 `oryn orb swap` 命令树（M37 热换、取消、回滚；M39 跨 provider）；client 在测试时替换为假服务端。
func newOrbSwapCmd(client func() (*apiClient, error)) *cobra.Command {
	var typ, provider string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "swap <orb-id> --type <类型> [--provider <provider-id>]",
		Short: "热换 orb：连同其上全部线程换成另一种类型（可换到另一个 provider）",
		Long: "热换 orb：等全部线程当前回合结束（期间新消息暂持）→ 拍快照 → 以新类型建 orb → 验证会话 → 改绑线程。\n" +
			"--provider 与来源不同时为跨 provider 热换：快照换成导出、导入工作区（仓库的整个 .git 与未被忽略的文件、线程会话、~/orb-backup/）；\n" +
			"被 .gitignore 忽略的文件（依赖、构建产物）、~/workspace 之外的家目录文件、系统软件包与运行中的进程不随迁。\n" +
			"受理后立即返回；进度用 `oryn orb show <orb-id>` 的 swap 字段查看。旧 orb 保留一段时间，可用 `oryn orb swap rollback <新 orb-id>` 回滚。",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if typ == "" {
				return usageErr("缺少 --type：目标 orb 类型（provider 的 orbTypes 之一）")
			}
			req := apigen.OrbSwapRequest{Type: typ}
			if provider != "" {
				req.Provider = &provider
			}
			return orbSwapRequest(cmd, client, http.MethodPost, "/api/v1/orbs/"+url.PathEscape(args[0])+"/swap", req, asJSON)
		},
	}
	cmd.Flags().StringVar(&typ, "type", "", "目标 orb 类型（必填）")
	cmd.Flags().StringVar(&provider, "provider", "", "目标 provider id；省略 = 来源的 provider，不同时为跨 provider 热换（导出、导入工作区）")
	cmd.Flags().BoolVar(&asJSON, "json", false, "输出原始 JSON")

	sub := func(use, short, method, suffix string) *cobra.Command {
		var asJSON bool
		c := &cobra.Command{
			Use:   use + " <orb-id>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return orbSwapRequest(cmd, client, method, "/api/v1/orbs/"+url.PathEscape(args[0])+suffix, nil, asJSON)
			},
		}
		c.Flags().BoolVar(&asJSON, "json", false, "输出原始 JSON")
		return c
	}
	cmd.AddCommand(
		sub("cancel", "取消未结束的热换（只在等待回合结束阶段可取消）", http.MethodDelete, "/swap"),
		sub("rollback", "回滚已完成的热换：线程搬回保留的旧 orb（<orb-id> 为换出来的新 orb；新 orb 上的改动会丢失）", http.MethodPost, "/swap/rollback"),
	)
	return cmd
}

// orbSwapRequest 发送搬迁请求并打印返回的 OrbSwap：--json 原样输出，否则逐行列出关键字段。
func orbSwapRequest(cmd *cobra.Command, client func() (*apiClient, error), method, path string, body any, asJSON bool) error {
	c, err := client()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err := c.do(cmd.Context(), method, path, body, &raw); err != nil {
		return err
	}
	if asJSON {
		return writeRawJSON(cmd.OutOrStdout(), raw)
	}
	var s apigen.OrbSwap
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	return printOrbSwap(cmd.OutOrStdout(), s)
}

// printOrbSwap 以「字段 值」两列输出一次搬迁；没有的可选字段不输出。
func printOrbSwap(w io.Writer, s apigen.OrbSwap) error {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	row := func(k, v string) { fmt.Fprintf(tw, "%s\t%s\n", k, v) }
	row("id", s.ID)
	row("kind", string(s.Kind))
	row("stage", string(s.Stage))
	row("from", s.FromOrbID)
	row("to", strOrDash(s.ToOrbID))
	row("type", s.TargetType)
	row("provider", s.TargetProvider)
	row("threads", strconv.Itoa(len(s.ThreadIds)))
	if s.ArchiveID != nil {
		row("archive", *s.ArchiveID)
	}
	row("cancellable", strconv.FormatBool(s.Cancellable))
	if s.RetainUntil != nil {
		row("retain until", time.UnixMilli(*s.RetainUntil).Local().Format(time.DateTime))
	}
	switch {
	case s.ErrorCode != nil && s.Error != nil:
		row("error", *s.ErrorCode+": "+*s.Error)
	case s.ErrorCode != nil:
		row("error", *s.ErrorCode)
	case s.Error != nil:
		row("error", *s.Error)
	}
	return tw.Flush()
}

func init() {
	orbLsCmd.Flags().Bool("json", false, "输出 JSON")
	orbLsCmd.Flags().String("state", "", "只列出该状态")
	orbLsCmd.Flags().Bool("all", false, "包含已删除的 orb")
	orbPauseCmd.Flags().String("mode", "freeze", "freeze 或 stop")
	orbMetricsCmd.Flags().Bool("json", false, "输出 JSON")
	orbMetricsCmd.Flags().Duration("since", time.Hour, "起始时间（距今）")
	orbMetricsCmd.Flags().Int("step", 0, "降采样步长（秒）；0 = 原始采样")
	orbCmd.AddCommand(orbLsCmd, orbShowCmd, orbPauseCmd, orbResumeCmd, orbRmCmd, orbMetricsCmd, newOrbSwapCmd(newClient))
	orbCmd.AddCommand(orbSetupCmd, orbServiceCmd, orbDesktopCmd)
	root.AddCommand(orbCmd)
}
