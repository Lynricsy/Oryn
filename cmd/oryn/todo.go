package main

import (
	"context"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// `oryn todo ls|add`：orb 内的 agent 看与加所在项目的待办，经 orbd 本地控制口转成 ctl todo.list / todo.add。
// 勾选与删除由主人决定，这里不提供。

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
	todoCmd.AddCommand(todoLsCmd, todoAddCmd)
	root.AddCommand(todoCmd)
}
