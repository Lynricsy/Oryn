package main

import (
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// `oryn refs [kind]`（M51）：orb 内的 agent 列出可以在回复里写成 `oryn://<kind>/<id>` 的 Oryn 对象（线程、项目、artifact、
// 对话密钥的名字、box、模型），经 orbd 本地控制口转成 ctl refs.list，由控制面按调用方线程的可见性列出。Core 扩展工具
// list_refs 是同一个入口（orb 与 Runner 都有；Runner 没有 oryn 命令）。kind 的合法取值由控制面校验。

var refsCmd = &cobra.Command{
	Use:   "refs [kind]",
	Short: "列出可以在回复里引用的 Oryn 对象（orb 内；kind：thread、project、artifact、secret、box、model）",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		if !inOrb() {
			return usageErr("oryn refs only works inside an orb thread")
		}
		caller, err := callerThread()
		if err != nil {
			return err
		}
		p := apigen.LinkCtlRefsListParams{ThreadID: caller}
		if len(args) == 1 {
			p.Kind = &args[0]
		}
		var res apigen.LinkCtlRefsListResult
		if err := sockCall(cmd.Context(), orbsock.MethodRefsList, p, &res, nil); err != nil {
			return sockErr(err)
		}
		if asJSON {
			return printJSONTo(cmd.OutOrStdout(), res)
		}
		out := cmd.OutOrStdout()
		if len(res.Items) == 0 {
			fmt.Fprintln(out, "没有可引用的对象")
			return nil
		}
		// 标题与说明是别人写的文本，经 termText 去掉控制字符
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "REF\tKIND\tTITLE\tDETAIL")
		for _, it := range res.Items {
			detail := ""
			if it.Detail != nil {
				detail = *it.Detail
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", it.Ref, it.Kind, termText(it.Title), termText(detail))
		}
		return tw.Flush()
	},
}

func init() {
	refsCmd.Flags().Bool("json", false, "以 JSON 输出结果")
	root.AddCommand(refsCmd)
}
