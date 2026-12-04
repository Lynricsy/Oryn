package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// `oryn profile ls|use|none`：orb 内的 agent 查看与换用桌面浏览器的 Profile（M36），经 orbd 本地控制口转成
// ctl desktop.profile.list / desktop.profile.use，由控制面校验。只能选主人开了「允许 Agent 选用」的 Profile；
// 被另一台 orb 独占时只能只读使用，从不接管；use / none 在浏览器以新 Profile 重启、DevTools 就绪之后才返回。
// 退出码：0 成功；1 被控制面拒绝（profile_not_allowed、profile_in_use、control_user、automation_orb、启动失败）；2 调用错误。

const exitProfileRejected = 1

var profileCmd = &cobra.Command{
	Use:   "profile",
	Short: "桌面浏览器的 Profile（orb 内）",
}

var profileLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "列出可以选用的 Profile（主人允许 Agent 选用的，加上当前的）",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		return profileLs(cmd.Context(), asJSON, cmd.OutOrStdout())
	},
}

var profileUseCmd = &cobra.Command{
	Use:   "use <名称>",
	Short: "换用一个 Profile，浏览器以它重启、DevTools 就绪后返回",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		readonly, _ := cmd.Flags().GetBool("readonly")
		if strings.TrimSpace(args[0]) == "" {
			return usageErr("Profile 名称不能为空；不使用 Profile 请用 `oryn profile none`")
		}
		return profileUse(cmd.Context(), args[0], readonly, cmd.OutOrStdout())
	},
}

var profileNoneCmd = &cobra.Command{
	Use:   "none",
	Short: "不使用 Profile（浏览器不带主人的登录态），浏览器重启、DevTools 就绪后返回",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return profileUse(cmd.Context(), "", false, cmd.OutOrStdout())
	},
}

// profileCaller 返回调用方线程；不在 orb 内时是调用错误。
func profileCaller() (string, error) {
	if !inOrb() {
		return "", usageErr("`oryn profile` 只能在 orb 内使用")
	}
	return callerThread()
}

// profileErr 把控制口错误转成退出码：控制面的拒绝与启动失败为 1，调用错误（参数、调用方线程、orbd 不可达）为 2。
// profile_in_use 换成带 `--readonly` 用法的提示；name 是请求的 Profile 名字。
func profileErr(err error, name string) error {
	var e *orbsock.Error
	if !errors.As(err, &e) {
		return sockErr(err)
	}
	switch e.Code {
	case orbsock.CodeInvalidParams, orbsock.CodeMethodNotFound, orbsock.CodeForbidden:
		return sockErr(err)
	case orbsock.CodeProfileInUse:
		q := shellArg(name)
		return &exitCodeError{code: exitProfileRejected, err: fmt.Errorf(
			"profile %q is in use by another orb; run \"oryn profile use %s --readonly\" for a read-only copy (changes are not saved), or ask the owner to take it over in Oryn",
			name, q)}
	}
	return &exitCodeError{code: exitProfileRejected, err: err}
}

// shellSafe 是可以不加引号直接写进命令行的名字。
var shellSafe = regexp.MustCompile(`^[\p{L}\p{N}_.@%+=:,/-]+$`)

// shellArg 在名字含空白或 shell 元字符时加单引号，提示里的命令可以原样复制运行。
func shellArg(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func profileLs(ctx context.Context, asJSON bool, out io.Writer) error {
	caller, err := profileCaller()
	if err != nil {
		return err
	}
	var res apigen.LinkCtlProfileListResult
	if err := sockCall(ctx, orbsock.MethodProfileList, apigen.LinkCtlProfileListParams{ThreadID: caller}, &res, nil); err != nil {
		return profileErr(err, "")
	}
	if asJSON {
		return printJSONTo(out, res)
	}
	if len(res.Profiles) == 0 {
		fmt.Fprintln(out, "没有可以选用的 Profile：主人在 Oryn 里给 Profile 开启「允许 Agent 选用」后才会列在这里")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tCURRENT\tIN USE\tSITES\tPROXY")
	for _, p := range res.Profiles {
		current, inUse, sites, proxy := "-", "no", "-", "-"
		if p.Current {
			current = "yes"
			if p.Mode != nil {
				current = string(*p.Mode)
			}
		}
		if p.InUse {
			inUse = "yes (readonly only)"
		}
		if p.SiteCount != nil {
			sites = "~" + strconv.FormatInt(*p.SiteCount, 10)
		}
		if p.ProxyName != nil {
			proxy = termText(*p.ProxyName)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", termText(p.Name), current, inUse, sites, proxy)
	}
	return tw.Flush()
}

// profileUse 以调用方线程的名义换用 Profile（name 为空 = 不用），成功后打印 profile / browser（以及 proxy）各一行。
func profileUse(ctx context.Context, name string, readonly bool, out io.Writer) error {
	caller, err := profileCaller()
	if err != nil {
		return err
	}
	p := apigen.LinkCtlProfileUseParams{ThreadID: caller, Name: name}
	if readonly {
		p.Readonly = &readonly
	}
	var res apigen.LinkCtlProfileUseResult
	if err := sockCall(ctx, orbsock.MethodProfileUse, p, &res, nil); err != nil {
		return profileErr(err, name)
	}
	if res.Profile != nil {
		fmt.Fprintf(out, "profile %s %s\n", termText(res.Profile.Name), res.Profile.Mode)
	} else {
		fmt.Fprintln(out, "profile none")
	}
	fmt.Fprintf(out, "browser %s\n", res.Browser)
	if res.Proxy != nil {
		fmt.Fprintf(out, "proxy %s\n", termText(*res.Proxy))
	}
	return nil
}

func init() {
	profileLsCmd.Flags().Bool("json", false, "以 JSON 输出结果")
	profileUseCmd.Flags().Bool("readonly", false, "以只读副本使用（改动不保存）；Profile 被别的 orb 占用时只能这样用")
	profileCmd.AddCommand(profileLsCmd, profileUseCmd, profileNoneCmd)
	root.AddCommand(profileCmd)
}
