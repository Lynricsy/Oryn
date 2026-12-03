package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

var projectCmd = &cobra.Command{
	Use:   "project",
	Short: "项目管理",
}

var projectCreateOpts struct {
	repo, branch, setup, resume, provider, orbType, color string
	gitName, gitEmail, remote                             string
	shallow, json, hosted, push                           bool
}

var projectCreateCmd = &cobra.Command{
	Use:   "create <name>",
	Short: "新建项目（--setup / --resume 可用 @文件 读取脚本）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		o := projectCreateOpts
		switch {
		case (o.hosted || o.push) && o.repo != "":
			return usageErr("--hosted / --push 与 --repo 只能二选一")
		case o.push && o.branch != "":
			return usageErr("--push 以当前分支作基线，不能再给 --branch")
		case o.remote != "" && !o.push:
			return usageErr("--remote 只能与 --push 同用")
		}
		req := apigen.ProjectCreate{Name: args[0], ShallowClone: new(o.shallow)}
		if o.hosted {
			req.Hosted = new(true)
		}
		var err error
		set := func(dst **string, v string) {
			if v != "" && err == nil {
				if path, ok := strings.CutPrefix(v, "@"); ok {
					var b []byte
					if b, err = os.ReadFile(path); err != nil {
						return
					}
					v = string(b)
				}
				*dst = new(v)
			}
		}
		set(&req.RepoURL, o.repo)
		set(&req.BaseBranch, o.branch)
		set(&req.SetupScript, o.setup)
		set(&req.ResumeScript, o.resume)
		set(&req.DefaultProvider, o.provider)
		set(&req.DefaultOrbType, o.orbType)
		set(&req.Color, o.color)
		if err != nil {
			return err
		}
		id, err := gitIdentityFlags(o.gitName, o.gitEmail)
		if err != nil {
			return err
		}
		if id != nil {
			req.GitAuthorName, req.GitAuthorEmail = &id.Name, &id.Email
		}
		c, err := newClient()
		if err != nil {
			return err
		}
		var p apigen.Project
		if o.push {
			cred, err := loadCredentials()
			if err != nil {
				return err
			}
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			remote := cmp.Or(o.remote, "origin")
			if p, err = projectPush(cmd.Context(), c, cred.URL, wd, req, remote, o.remote != "", cmd.OutOrStdout(), cmd.ErrOrStderr()); err != nil {
				return err
			}
		} else if err := c.do(cmd.Context(), http.MethodPost, "/api/v1/projects", req, &p); err != nil {
			return err
		}
		if o.json {
			return printJSON(p)
		}
		fmt.Println(p.ID)
		return nil
	},
}

var projectUpdateOpts struct {
	gitName, gitEmail string
	clearGit, json    bool
}

var projectUpdateCmd = &cobra.Command{
	Use:   "update <name|id>",
	Short: "修改项目（目前支持 git 提交身份覆盖）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		o := projectUpdateOpts
		id, err := gitIdentityFlags(o.gitName, o.gitEmail)
		if err != nil {
			return err
		}
		var req apigen.ProjectPatch
		switch {
		case o.clearGit && id != nil:
			return fmt.Errorf("--clear-git 不能与 --git-name / --git-email 同用")
		case o.clearGit:
			req.GitAuthorName, req.GitAuthorEmail = new(""), new("")
		case id != nil:
			req.GitAuthorName, req.GitAuthorEmail = &id.Name, &id.Email
		default:
			return fmt.Errorf("没有要修改的字段（--git-name 与 --git-email，或 --clear-git）")
		}
		c, err := newClient()
		if err != nil {
			return err
		}
		pid, err := resolveProject(cmd.Context(), c, args[0])
		if err != nil {
			return err
		}
		var p apigen.Project
		if err := c.do(cmd.Context(), http.MethodPatch, "/api/v1/projects/"+pid, req, &p); err != nil {
			return err
		}
		if o.json {
			return printJSON(p)
		}
		fmt.Println(p.ID)
		return nil
	},
}

var projectLsOpts struct{ json, archived bool }

var projectLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "列出项目",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		path := "/api/v1/projects"
		if projectLsOpts.archived {
			path += "?archived=true"
		}
		var list apigen.ProjectList
		if err := c.do(cmd.Context(), http.MethodGet, path, nil, &list); err != nil {
			return err
		}
		if projectLsOpts.json {
			return printJSON(list)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tID\tREPO\tBRANCH")
		for _, p := range list.Projects {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Name, p.ID, deref(p.RepoURL), deref(p.BaseBranch))
		}
		return tw.Flush()
	},
}

func deref(s *string) string {
	if s == nil || *s == "" {
		return "-"
	}
	return *s
}

// orDash 把空串显示为 "-"（表格列不能空，否则 tabwriter 错位）。
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

var projectSnapshotsCmd = &cobra.Command{
	Use:   "snapshots",
	Short: "项目快照（ls / rm）",
}

var projectSnapshotsLsOpts struct{ json bool }

var projectSnapshotsLsCmd = &cobra.Command{
	Use:   "ls <name|id>",
	Short: "列出项目快照（含 building / ready / retired）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		return projectSnapshotsLs(cmd.Context(), c, args[0], projectSnapshotsLsOpts.json, time.Now(), os.Stdout)
	},
}

var projectSnapshotsRmOpts struct{ orbType string }

var projectSnapshotsRmCmd = &cobra.Command{
	Use:   "rm <name|id>",
	Short: "清除项目快照（把 ready 快照退役，镜像由控制面异步回收）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		return projectSnapshotsRm(cmd.Context(), c, args[0], projectSnapshotsRmOpts.orbType, os.Stdout)
	},
}

// projectSnapshotsLs 打印项目快照表：类型、provider、状态、退役原因、提交前 7 位、血统年龄、大小、使用次数；
// 有预构建记录时（M35）再打印一张预构建表：类型、provider、状态、目标提交前 7 位、距下次可开建、最近错误。
// 服务端给的文本都经 termText 清掉控制字符（baseCommit 来自 orb，不可信），再按字符截断。
func projectSnapshotsLs(ctx context.Context, c *apiClient, name string, asJSON bool, now time.Time, w io.Writer) error {
	pid, err := resolveProject(ctx, c, name)
	if err != nil {
		return err
	}
	var list apigen.ProjectSnapshotList
	if err := c.do(ctx, http.MethodGet, "/api/v1/projects/"+pid+"/snapshots", nil, &list); err != nil {
		return err
	}
	if asJSON {
		return printJSONTo(w, list)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TYPE\tPROVIDER\tSTATE\tREASON\tCOMMIT\tAGE\tSIZE\tUSES")
	for _, s := range list.Snapshots {
		provider := termText(s.ProviderID)
		if s.ProviderName != nil && termText(*s.ProviderName) != "" {
			provider = termText(*s.ProviderName)
		}
		commit := "-"
		if s.BaseCommit != nil {
			if c := []rune(termText(*s.BaseCommit)); len(c) > 0 {
				commit = string(c[:min(7, len(c))])
			}
		}
		size := "-"
		if s.SizeBytes != nil {
			size = fmtBytes(*s.SizeBytes)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\n", orDash(termText(s.Type)), orDash(provider), orDash(termText(string(s.State))),
			orDash(termText(deref(s.RetireReason))), commit, fmtDur(max(0, now.UnixMilli()-s.LineageAt)), size, s.UseCount)
	}
	if err := tw.Flush(); err != nil || len(list.Prebuilds) == 0 {
		return err
	}
	fmt.Fprintln(w)
	tw = tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TYPE\tPROVIDER\tPREBUILD\tTARGET\tNEXT\tERROR")
	for _, p := range list.Prebuilds {
		provider := termText(p.ProviderID)
		if p.ProviderName != nil && termText(*p.ProviderName) != "" {
			provider = termText(*p.ProviderName)
		}
		target := "-"
		if p.TargetCommit != nil {
			if c := []rune(termText(*p.TargetCommit)); len(c) > 0 {
				target = string(c[:min(7, len(c))])
			}
		}
		next := "-"
		if p.NextAt != nil {
			next = fmtDur(max(0, *p.NextAt-now.UnixMilli()))
		}
		errText := []rune(termText(deref(p.LastError)))
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", orDash(termText(p.Type)), orDash(provider), orDash(termText(string(p.State))),
			target, next, orDash(string(errText[:min(60, len(errText))])))
	}
	return tw.Flush()
}

// projectSnapshotsRm 退役项目快照；orbType 非空时只退役该类型。
func projectSnapshotsRm(ctx context.Context, c *apiClient, name, orbType string, w io.Writer) error {
	pid, err := resolveProject(ctx, c, name)
	if err != nil {
		return err
	}
	path := "/api/v1/projects/" + pid + "/snapshots"
	if orbType != "" {
		path += "?" + url.Values{"type": {orbType}}.Encode()
	}
	if err := c.do(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return err
	}
	if orbType != "" {
		fmt.Fprintf(w, "已清除项目 %s 的 %s 类型快照\n", name, orbType)
	} else {
		fmt.Fprintf(w, "已清除项目 %s 的全部快照\n", name)
	}
	return nil
}

// fmtBytes：字节数 → 812B / 4.0KiB / 1.3GiB。
func fmtBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%ciB", float64(n)/float64(div), "KMGTP"[exp])
}

func init() {
	f := projectCreateCmd.Flags()
	f.StringVar(&projectCreateOpts.repo, "repo", "", "仓库 URL")
	f.StringVar(&projectCreateOpts.branch, "branch", "", "基线分支")
	f.StringVar(&projectCreateOpts.setup, "setup", "", "setup 脚本内容，或 @文件")
	f.StringVar(&projectCreateOpts.resume, "resume", "", "resume 脚本内容，或 @文件")
	f.StringVar(&projectCreateOpts.provider, "provider", "", "默认 provider 名称")
	f.StringVar(&projectCreateOpts.orbType, "type", "", "默认 orb 类型")
	f.StringVar(&projectCreateOpts.color, "color", "", "颜色")
	f.StringVar(&projectCreateOpts.gitName, "git-name", "", "本项目 orb 的 git user.name（须与 --git-email 同用）")
	f.StringVar(&projectCreateOpts.gitEmail, "git-email", "", "本项目 orb 的 git user.email")
	f.BoolVar(&projectCreateOpts.shallow, "shallow", false, "浅克隆（--depth 1）")
	f.BoolVar(&projectCreateOpts.hosted, "hosted", false, "新建 Oryn 托管的空白仓库（带初始提交）")
	f.BoolVar(&projectCreateOpts.push, "push", false, "把当前目录的 git 仓库建成托管项目并推上去（基线 = 当前分支）")
	f.StringVar(&projectCreateOpts.remote, "remote", "", "--push 时加的远端名（缺省 origin）")
	f.BoolVar(&projectCreateOpts.json, "json", false, "输出 JSON")
	f = projectUpdateCmd.Flags()
	f.StringVar(&projectUpdateOpts.gitName, "git-name", "", "本项目 orb 的 git user.name（须与 --git-email 同用）")
	f.StringVar(&projectUpdateOpts.gitEmail, "git-email", "", "本项目 orb 的 git user.email")
	f.BoolVar(&projectUpdateOpts.clearGit, "clear-git", false, "清除本项目的 git 身份覆盖（回落到全局默认）")
	f.BoolVar(&projectUpdateOpts.json, "json", false, "输出 JSON")
	projectLsCmd.Flags().BoolVar(&projectLsOpts.json, "json", false, "输出 JSON")
	projectLsCmd.Flags().BoolVar(&projectLsOpts.archived, "archived", false, "只列出已归档项目")
	projectSnapshotsLsCmd.Flags().BoolVar(&projectSnapshotsLsOpts.json, "json", false, "输出 JSON")
	projectSnapshotsRmCmd.Flags().StringVar(&projectSnapshotsRmOpts.orbType, "type", "", "只清除该 orb 类型的快照（缺省 = 全部类型）")
	projectSnapshotsCmd.AddCommand(projectSnapshotsLsCmd, projectSnapshotsRmCmd)
	projectCmd.AddCommand(projectCreateCmd, projectUpdateCmd, projectLsCmd, projectSnapshotsCmd)
	root.AddCommand(projectCmd)
}
