package main

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// `oryn repo ls|add`（M53）：orb 内的 agent 看本线程挂载了哪些关联仓库、主项目里还有哪些可挂，并把需要的那个挂到
// ~/workspace/linked/<名字>；经 orbd 本地控制口转成 ctl repo.list / repo.add。不可信线程与全自动线程不能挂载。

var repoCmd = &cobra.Command{
	Use:   "repo",
	Short: "关联仓库（orb 内）",
}

var repoLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "列出本线程已挂载与可挂载的关联仓库",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		caller, err := repoCaller("ls")
		if err != nil {
			return err
		}
		var res apigen.LinkCtlRepoListResult
		if err := sockCall(cmd.Context(), orbsock.MethodRepoList, apigen.LinkCtlRepoListParams{ThreadID: caller}, &res, nil); err != nil {
			return sockErr(err)
		}
		if asJSON {
			return printJSONTo(cmd.OutOrStdout(), res)
		}
		out := cmd.OutOrStdout()
		if len(res.Mounted) == 0 {
			fmt.Fprintln(out, "没有挂载关联仓库")
		} else {
			fmt.Fprintln(out, "已挂载：")
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tSTATE\tPATH\tPROJECT\tREPO")
			for _, m := range res.Mounted {
				state := string(m.State)
				if m.Error != nil && *m.Error != "" {
					state += " (" + termText(*m.Error) + ")"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", m.Name, state, m.Path, termText(m.Project), termText(deref(m.Repo)))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
		}
		if len(res.Available) == 0 {
			return nil
		}
		fmt.Fprintln(out, "\n可挂载（oryn repo add <NAME>）：")
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tPROJECT\tREPO\tNOTE")
		for _, a := range res.Available {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.Name, termText(a.Project), termText(deref(a.Repo)), termText(orDash(a.Note)))
		}
		return tw.Flush()
	},
}

var repoAddCmd = &cobra.Command{
	Use:   "add <name>",
	Short: "把主项目的一个关联仓库挂到 ~/workspace/linked/<name>（等克隆结束，至多 5 分钟）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		caller, err := repoCaller("add")
		if err != nil {
			return err
		}
		name := strings.TrimSpace(args[0])
		if name == "" {
			return usageErr("挂载名不能为空")
		}
		var res apigen.LinkCtlRepoAddResult
		if err := sockCall(cmd.Context(), orbsock.MethodRepoAdd, apigen.LinkCtlRepoAddParams{ThreadID: caller, Name: name}, &res, nil); err != nil {
			return sockErr(err)
		}
		if asJSON {
			if err := printJSONTo(cmd.OutOrStdout(), res); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", res.Path, res.State)
		}
		switch res.State {
		case apigen.LinkCtlRepoAddResultStateFailed:
			reason := "unknown error"
			if res.Error != nil && *res.Error != "" {
				reason = *res.Error
			}
			return &exitCodeError{code: 1, err: fmt.Errorf("cloning %s failed: %s", res.Name, reason)}
		case apigen.LinkCtlRepoAddResultStatePending:
			fmt.Fprintln(cmd.ErrOrStderr(), "still cloning; check `oryn repo ls` later")
		}
		return nil
	},
}

// repoCaller 返回调用方线程；不在 orb 内时是调用错误。
func repoCaller(sub string) (string, error) {
	if !inOrb() {
		return "", usageErr("oryn repo %s only works inside an orb thread", sub)
	}
	return callerThread()
}

func init() {
	repoLsCmd.Flags().Bool("json", false, "以 JSON 输出结果")
	repoAddCmd.Flags().Bool("json", false, "以 JSON 输出结果")
	repoCmd.AddCommand(repoLsCmd, repoAddCmd)
	root.AddCommand(repoCmd)
}
