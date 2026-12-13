package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// `oryn todo ls|add|edit|rm|done`：orb 内的 agent 看与加所在项目的待办，能更正或撤回本线程自己登记、未完成、还没派给线程的那几条，
// 并能勾选项目里任何已经做完的待办（可附提交哈希）；经 orbd 本地控制口转成 ctl todo.list / todo.add / todo.edit / todo.remove /
// todo.done。删除与改别人登记的待办由主人决定，这里不提供。

var todoCmd = &cobra.Command{
	Use:   "todo",
	Short: "项目待办（orb 内）",
}

var todoLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "列出本线程所属项目的待办（缺省只列未完成的）",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		all, _ := cmd.Flags().GetBool("all")
		asJSON, _ := cmd.Flags().GetBool("json")
		caller, err := todoCaller("ls")
		if err != nil {
			return err
		}
		var res apigen.LinkCtlTodoListResult
		if err := sockCall(cmd.Context(), orbsock.MethodTodoList, apigen.LinkCtlTodoListParams{ThreadID: caller}, &res, nil); err != nil {
			return sockErr(err)
		}
		if asJSON {
			return printJSONTo(cmd.OutOrStdout(), res)
		}
		var rows []apigen.ProjectTodo
		for _, td := range res.Todos {
			if all || td.DoneAt == nil {
				rows = append(rows, td)
			}
		}
		out := cmd.OutOrStdout()
		if len(rows) == 0 {
			if all {
				fmt.Fprintln(out, "本项目没有待办")
			} else {
				fmt.Fprintln(out, "本项目没有未完成的待办")
			}
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSTATE\tTHREAD\tTEXT")
		for _, td := range rows {
			state, thread := "open", "-"
			if td.DoneAt != nil {
				state = "done"
			}
			if td.ThreadID != nil {
				thread = *td.ThreadID
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", td.ID, state, thread, termText(td.Text))
		}
		return tw.Flush()
	},
}

var todoAddCmd = &cobra.Command{
	Use:   "add <text>",
	Short: "给本线程所属项目加一条待办",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		res, err := todoAdd(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		if asJSON {
			return printJSONTo(cmd.OutOrStdout(), res)
		}
		fmt.Fprintln(cmd.OutOrStdout(), res.Todo.ID)
		return nil
	},
}

var todoEditCmd = &cobra.Command{
	Use:   "edit <id> <text>",
	Short: "更正本线程登记的一条待办（只限未完成、还没派给线程的）",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		caller, err := todoCaller("edit")
		if err != nil {
			return err
		}
		if strings.TrimSpace(args[1]) == "" {
			return usageErr("待办内容不能为空")
		}
		var res apigen.LinkCtlTodoEditResult
		p := apigen.LinkCtlTodoEditParams{ThreadID: caller, TodoID: args[0], Text: args[1]}
		if err := sockCall(cmd.Context(), orbsock.MethodTodoEdit, p, &res, nil); err != nil {
			return sockErr(err)
		}
		if asJSON {
			return printJSONTo(cmd.OutOrStdout(), res)
		}
		fmt.Fprintln(cmd.OutOrStdout(), res.Todo.ID)
		return nil
	},
}

var todoRmCmd = &cobra.Command{
	Use:   "rm <id>",
	Short: "撤回本线程登记的一条待办（只限未完成、还没派给线程的）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		caller, err := todoCaller("rm")
		if err != nil {
			return err
		}
		var res apigen.LinkCtlOkResult
		if err := sockCall(cmd.Context(), orbsock.MethodTodoRemove, apigen.LinkCtlTodoRemoveParams{ThreadID: caller, TodoID: args[0]}, &res, nil); err != nil {
			return sockErr(err)
		}
		fmt.Fprintln(cmd.ErrOrStderr(), "已撤回待办", args[0])
		return nil
	},
}

var todoDoneCmd = &cobra.Command{
	Use:   "done <id>",
	Short: "勾选一条已经做完的待办（任何人登记的都可以，可用 --commit 附上提交）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		rev, _ := cmd.Flags().GetString("commit")
		caller, err := todoCaller("done")
		if err != nil {
			return err
		}
		p := apigen.LinkCtlTodoDoneParams{ThreadID: caller, TodoID: args[0]}
		if c := resolveCommit(cmd.Context(), rev); c != "" {
			p.Commit = &c
		}
		var res apigen.LinkCtlTodoDoneResult
		if err := sockCall(cmd.Context(), orbsock.MethodTodoDone, p, &res, nil); err != nil {
			return sockErr(err)
		}
		if asJSON {
			return printJSONTo(cmd.OutOrStdout(), res)
		}
		fmt.Fprintln(cmd.OutOrStdout(), res.Todo.ID)
		return nil
	},
}

// resolveCommit 把 --commit 换成完整提交哈希：当前目录的 git 仓库认得它时（HEAD、分支名、短哈希）取 git 的结果；
// 认不得（不在仓库里、提交在别的仓库）时原样交给控制面校验。
func resolveCommit(ctx context.Context, rev string) string {
	rev = strings.TrimSpace(rev)
	if rev == "" {
		return ""
	}
	out, err := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}").Output()
	if err != nil {
		return rev
	}
	return strings.TrimSpace(string(out))
}

// todoCaller 返回调用方线程；不在 orb 内时是调用错误。
func todoCaller(sub string) (string, error) {
	if !inOrb() {
		return "", usageErr("oryn todo %s only works inside an orb thread", sub)
	}
	return callerThread()
}

// todoAdd 以调用方线程的身份加一条待办。
func todoAdd(ctx context.Context, text string) (apigen.LinkCtlTodoAddResult, error) {
	caller, err := todoCaller("add")
	if err != nil {
		return apigen.LinkCtlTodoAddResult{}, err
	}
	if strings.TrimSpace(text) == "" {
		return apigen.LinkCtlTodoAddResult{}, usageErr("待办内容不能为空")
	}
	var out apigen.LinkCtlTodoAddResult
	if err := sockCall(ctx, orbsock.MethodTodoAdd, apigen.LinkCtlTodoAddParams{ThreadID: caller, Text: text}, &out, nil); err != nil {
		return apigen.LinkCtlTodoAddResult{}, sockErr(err)
	}
	return out, nil
}

func init() {
	todoLsCmd.Flags().Bool("all", false, "包括已完成的")
	todoLsCmd.Flags().Bool("json", false, "以 JSON 输出结果")
	todoAddCmd.Flags().Bool("json", false, "以 JSON 输出结果")
	todoEditCmd.Flags().Bool("json", false, "以 JSON 输出结果")
	todoDoneCmd.Flags().Bool("json", false, "以 JSON 输出结果")
	todoDoneCmd.Flags().String("commit", "", "证明它已完成的提交（哈希，或当前仓库里的 HEAD、分支名等）")
	todoCmd.AddCommand(todoLsCmd, todoAddCmd, todoEditCmd, todoRmCmd, todoDoneCmd)
	root.AddCommand(todoCmd)
}
