package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// M38 S8：访问令牌（`oat_`）模式。访问令牌只能调对外线程接口 `/api/v1/external/threads…`，
// 所以 `thread new / show / send` 改走这组接口（各自只接受一个参数子集），其余命令在发请求前统一拒绝。

// errAccessTokenOnly 是访问令牌模式下不支持的命令的统一报错。
const errAccessTokenOnly = "访问令牌只能用于 oryn thread new / show / send"

// isAccessToken 判断令牌是不是访问令牌（`oat_` 前缀）。
func isAccessToken(token string) bool { return strings.HasPrefix(token, "oat_") }

// accessTokenAllowed 是访问令牌模式下放行的命令：走对外接口的 thread new / show / send，以及不用 CLI 凭据的本地命令
// （login 本身就是换凭据；provider run 用自己配置里的令牌文件；help 与 shell 补全不发请求）。
func accessTokenAllowed(cmd *cobra.Command) bool {
	switch cmd {
	case threadNewCmd, threadShowCmd, threadSendCmd, loginCmd, providerRunCmd:
		return true
	}
	top := cmd
	for top.HasParent() && top.Parent() != root {
		top = top.Parent()
	}
	switch top.Name() {
	case "help", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		return true
	}
	return false
}

// accessTokenGate 是根命令的 PersistentPreRunE：访问令牌模式下，放行之外的命令以退出码 2 结束，不发请求。
func accessTokenGate(cmd *cobra.Command, _ []string) error {
	if accessTokenAllowed(cmd) || !accessTokenMode() {
		return nil
	}
	return usageErr(errAccessTokenOnly)
}

// rejectAccessTokenFlags 在访问令牌模式下拒绝 allowed 之外的参数（退出码 2，不发请求）。
func rejectAccessTokenFlags(cmd *cobra.Command, allowed ...string) error {
	var bad []string
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Changed && !slices.Contains(allowed, f.Name) {
			bad = append(bad, "--"+f.Name)
		}
	})
	if len(bad) == 0 {
		return nil
	}
	return usageErr("访问令牌下的 `%s` 只接受 --%s（不支持 %s）", cmd.CommandPath(), strings.Join(allowed, "、--"), strings.Join(bad, " "))
}

// externalThreadPath 是对外线程接口的路径；id 为空时是集合。
func externalThreadPath(id string) string {
	if id == "" {
		return "/api/v1/external/threads"
	}
	return "/api/v1/external/threads/" + url.PathEscape(id)
}

// patThreadNew 是访问令牌下的 `thread new`：--project 原样作 `project`（服务端按 id 或名称解析），
// stdout 打印线程 id（--json 时打印 ExternalThread），网页地址打到 stderr。
func patThreadNew(cmd *cobra.Command, c *apiClient, prompt string) error {
	if err := rejectAccessTokenFlags(cmd, "project", "title", "label", "json"); err != nil {
		return err
	}
	o := threadNewOpts
	req := apigen.ExternalCreateThreadRequest{Message: prompt, Labels: o.labels}
	if o.project != "" {
		req.Project = &o.project
	}
	if o.title != "" {
		req.Title = &o.title
	}
	var t apigen.ExternalThread
	if err := c.do(cmd.Context(), http.MethodPost, externalThreadPath(""), req, &t); err != nil {
		return err
	}
	if o.json {
		return printJSONTo(cmd.OutOrStdout(), t)
	}
	fmt.Fprintln(cmd.OutOrStdout(), t.ID)
	fmt.Fprintln(cmd.ErrOrStderr(), termText(t.URL))
	return nil
}

// patThreadShow 是访问令牌下的 `thread show`：默认读线程状态；--entries 时跟随 nextCursor 读完全部消息，逐条打印 `[role] text`。
func patThreadShow(cmd *cobra.Command, c *apiClient, id string) error {
	if err := rejectAccessTokenFlags(cmd, "json", "entries"); err != nil {
		return err
	}
	ctx, w := cmd.Context(), cmd.OutOrStdout()
	if threadShowOpts.entries {
		return patPrintMessages(ctx, c, id, w)
	}
	var t apigen.ExternalThread
	if err := c.do(ctx, http.MethodGet, externalThreadPath(id), nil, &t); err != nil {
		return err
	}
	if threadShowOpts.json {
		return printJSONTo(w, t)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "ID\t%s\nTitle\t%s\nState\t%s\nStatus\t%s\nSettled\t%t\n", t.ID, termText(t.Title), t.State, t.Status, t.Settled)
	if t.ProjectID != nil {
		fmt.Fprintf(tw, "Project\t%s\n", *t.ProjectID)
	}
	if len(t.Labels) > 0 {
		fmt.Fprintf(tw, "Labels\t%s\n", termText(strings.Join(t.Labels, ", ")))
	}
	if t.Archived {
		fmt.Fprintln(tw, "Archived\ttrue")
	}
	fmt.Fprintf(tw, "URL\t%s\nUpdated\t%s\n", termText(t.URL), time.UnixMilli(t.UpdatedAt).Local().Format(time.DateTime))
	if err := tw.Flush(); err != nil {
		return err
	}
	if t.LastAssistantText != nil && *t.LastAssistantText != "" {
		fmt.Fprintln(w)
		return copyTermSafe(w, strings.NewReader(strings.TrimRight(*t.LastAssistantText, "\n")+"\n"))
	}
	return nil
}

// patPrintMessages 从头分页读 `/messages`（每页 200 条），直到 hasMore 为假。
func patPrintMessages(ctx context.Context, c *apiClient, id string, w io.Writer) error {
	cursor := ""
	for {
		q := url.Values{"limit": {"200"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page apigen.ExternalMessagePage
		if err := c.do(ctx, http.MethodGet, externalThreadPath(id)+"/messages?"+q.Encode(), nil, &page); err != nil {
			return err
		}
		for _, m := range page.Messages {
			if err := copyTermSafe(w, strings.NewReader(fmt.Sprintf("[%s] %s\n", m.Role, m.Text))); err != nil {
				return err
			}
		}
		if !page.HasMore {
			return nil
		}
		if page.NextCursor == nil || *page.NextCursor == "" || *page.NextCursor == cursor {
			return fmt.Errorf("服务端返回 hasMore 但没有给出新的 nextCursor")
		}
		cursor = *page.NextCursor
	}
}

// patThreadSend 是访问令牌下的 `thread send`：`POST …/messages`，`steer` 缺省为真，--queue 映射为 `steer: false`；
// 服务端受理即返回（202），不等 agent 应答。
func patThreadSend(cmd *cobra.Command, c *apiClient, id, message string) error {
	if err := rejectAccessTokenFlags(cmd, "queue"); err != nil {
		return err
	}
	req := apigen.ExternalPostMessageRequest{Message: message, Steer: new(!threadSendOpts.queue)}
	var out apigen.ExternalMessageAccepted
	if err := c.do(cmd.Context(), http.MethodPost, externalThreadPath(id)+"/messages", req, &out); err != nil {
		return err
	}
	fmt.Fprintln(cmd.ErrOrStderr(), "已发送")
	return nil
}
