// Package fsarchive 把一台 orb 上的用户内容整份打成 tar，并在另一台 orb 上原样放回（工作区归档 v2，docs/protocol.md
// 「工作区归档」）。规则是「先全收再排除」：
//
//   - $HOME 下的全部内容，除了调用方给出的排除表（令牌、下发文件、运行时文件）与能确定可以重新生成的缓存目录；
//   - $HOME 以外，凡与镜像基线（镜像构建的最后一步写下）不同的文件：装过的软件包、改过的系统配置、放在别处的仓库与
//     工作树都在内。旧镜像没有基线，改收镜像落盘之后变过的文件（imageTime）。
//
// 读不了、类型不支持、判断不了的内容一律作为 Issue 报出，由控制面保留原 orb；从不静默漏掉。
//
// 归档以 root 读写才能收全并还原属主：orbd 以 `sudo -n orbd workspace-archive` 起助手进程，两边经 stdin / stdout 说
// Serve 的协议；没有 sudo 的宿主机（process 驱动）上 orbd 在进程内调用同一个 Serve，只收 $HOME。
package fsarchive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Version 是本包写出的归档格式与完整性检查的版本（1 是 M39 只含工作区的格式，由 orbd 的 wsarchive.go 导入）。
const Version = 2

// Helper 是 orbd 的隐藏子命令名（助手进程）。
const Helper = "workspace-archive"

// BaselinePath 是镜像里基线文件的位置。
const BaselinePath = "/usr/local/share/oryn/baseline.gz"

// Issue 的原因（openapi WorkspaceArchiveIssue.reason）。
const (
	// ReasonUnreadable：读不了（没有权限或 I/O 错误）。
	ReasonUnreadable = "unreadable"
	// ReasonChanged：开始保存之后又有变化。
	ReasonChanged = "changed"
	// ReasonUnsupported：设备节点等不能放进归档的类型。
	ReasonUnsupported = "unsupported_type"
	// ReasonDockerData：orb 里的 Docker 有镜像、容器或卷；它们不能作为普通文件搬走。
	ReasonDockerData = "docker_data"
	// ReasonNoBaseline：镜像里没有基线文件，也推不出镜像是何时落盘的，分不清哪些系统文件是用户的。
	ReasonNoBaseline = "no_baseline"
	// ReasonProfileUnsaved：绑定的浏览器 Profile 有没保存回控制面的改动（orbd 判定）。
	ReasonProfileUnsaved = "profile_unsaved"
	// ReasonConfigUnsaved：改过的 omp 配置由控制面重写、不进归档，而控制面没能留底。由 orbd 给出。
	ReasonConfigUnsaved = "config_unsaved"
)

// maxIssues 是一次报告里列出的条数上限；总数另记。
const maxIssues = 20

// Issue 是一处不能完整保存的内容。
type Issue struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Report 是扫描的结果。Version 与 Issues 总是写出：控制面只把「认识的版本 + 明确为空的 Issues」当成完整。
type Report struct {
	Version    int     `json:"version"`
	Issues     []Issue `json:"issues"`
	IssueCount int     `json:"issueCount"`
	// Bytes 是用户内容的总字节数（普通文件大小之和，硬链接只计一次）。
	Bytes int64 `json:"bytes"`
}

func (r *Report) add(path, reason string) {
	r.IssueCount++
	if len(r.Issues) < maxIssues {
		r.Issues = append(r.Issues, Issue{Path: path, Reason: reason})
	}
}

// IssueError 是打包中途遇到的一处不能保存的内容。
type IssueError struct{ Issue Issue }

func (e *IssueError) Error() string { return fmt.Sprintf("%s (%s)", e.Issue.Path, e.Issue.Reason) }

// ErrUnsupported 表示这个平台没有工作区归档（只在 Linux 的 orb 上使用）。
var ErrUnsupported = errors.New("fsarchive: only supported on linux")

// Request 是 Serve 的请求（stdin 的第一行 JSON；import 的 tar 紧随其后）。
type Request struct {
	// Op 是 export、check、import 或 thaw。
	Op string `json:"op"`
	// Home 是 $HOME 的绝对路径；Exclude 是其下不进归档、导入时也不动的相对路径（文件或整个目录）。
	Home    string   `json:"home"`
	Exclude []string `json:"exclude,omitempty"`
	// System 为真时连同 $HOME 以外的文件；Root 与 Baseline 只供测试改写（缺省 / 与 BaselinePath）。
	System   bool   `json:"system,omitempty"`
	Root     string `json:"root,omitempty"`
	Baseline string `json:"baseline,omitempty"`
	// State 是 export 记下扫描结果、check 据此判断有没有变化的文件（在 Home 的排除范围内，所在目录由调用方事先建好）。
	State string `json:"state,omitempty"`
	// Freeze 为真时先暂停 orbd 以外的进程（OrbdPID 及其祖先除外），让内容停在同一时刻；thaw 恢复它们。
	Freeze  bool `json:"freeze,omitempty"`
	OrbdPID int  `json:"orbdPid,omitempty"`
	// Known 是调用方已经知道的问题，并进 Report。
	Known []Issue `json:"known,omitempty"`
	// Threads、Linked 原样写进 manifest。
	Threads []string `json:"threads,omitempty"`
	Linked  []string `json:"linked,omitempty"`
	// Conflicts 是导入时放不回原处的系统文件的副本目录（$HOME 下）。
	Conflicts string `json:"conflicts,omitempty"`
	// Check 为真时 import 只验收（目标是用完即弃的沙箱）：目录、链接、属主、权限与时间照常落盘并读回，文件内容只在流里核对
	// sha256，落盘的是同样大小、不占数据块的空洞文件。
	Check bool `json:"check,omitempty"`
	// Reserve 是 import 期间 Home 所在文件系统要留下的可用空间；低于它就停。
	Reserve int64 `json:"reserve,omitempty"`
}

// Need 是导入要占用的：数据字节数与 inode 数（每个条目至多一个）。
type Need struct{ Bytes, Entries int64 }

// ImportResult 是 import 的结果。
type ImportResult struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
	// Conflicts 是因镜像不同没有放回原处、改存到 Request.Conflicts 下的系统文件数。
	Conflicts int64 `json:"conflicts,omitempty"`
	// Linked 是归档里的关联仓库挂载名。
	Linked []string `json:"linked,omitempty"`
}

// 磁盘放不下的两种情形：空间不够，或 inode 用尽（大量小文件时空间还有，也建不了新文件）。
const (
	FullSpace  = "space"
	FullInodes = "inodes"
)

// Failure 是一次失败的 JSON 形式（助手进程写到 stderr 的最后一行）。
type Failure struct {
	Message string `json:"message"`
	Issue   *Issue `json:"issue,omitempty"`
	// Full 非空表示目标的磁盘放不下：FullSpace 或 FullInodes。
	Full string `json:"full,omitempty"`
}

func (f *Failure) Error() string { return f.Message }

// AsFailure 把错误化成 Failure，带上其中的 IssueError。
func AsFailure(err error) *Failure {
	var f *Failure
	if errors.As(err, &f) {
		return f
	}
	f = &Failure{Message: err.Error()}
	var ie *IssueError
	if errors.As(err, &ie) {
		f.Issue = &ie.Issue
	}
	return f
}

// Main 是助手进程的入口：执行 stdin 上的一个请求，返回退出码。
func Main(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) int {
	if err := Serve(ctx, stdin, stdout); err != nil {
		b, _ := json.Marshal(AsFailure(err))
		_, _ = stderr.Write(append(b, '\n'))
		return 1
	}
	return 0
}

// Complete 报告归档的 manifest 是否证明用户内容都保存了：版本是当前这版，且问题清单明确给出并为空。旧格式只收工作区、报不出漏了
// 什么；字段缺失、版本不认识都不算。
func Complete(manifest []byte) error {
	var m struct {
		Version int      `json:"version"`
		Issues  *[]Issue `json:"issues"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	switch {
	case m.Version != Version:
		return fmt.Errorf("archive version %d does not record what was left out", m.Version)
	case m.Issues == nil:
		return errors.New("the archive does not say whether anything was left out")
	case len(*m.Issues) > 0:
		return &IssueError{Issue: (*m.Issues)[0]}
	}
	return nil
}
