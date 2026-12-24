package orbs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/fsarchive"
)

// 工作区归档（docs/protocol.md「工作区归档」）：orbd 本机 API 的薄封装，经 Do 在 fs 流上流式调用。
// 只做特性检查、拼请求与解析应答；归档的落盘、加密与状态机在 internal/wsarchive。

const (
	// FeatureWorkspaceArchive 是 orbd 完整保存与恢复工作区的 hello 特性。只含工作区的旧特性 workspace-archive 不算：那样的
	// orbd 只报得出它收了什么，报不出漏了什么。
	FeatureWorkspaceArchive = "workspace-archive-2"
	// FeatureArchiveKeeper：这条 link 的对端是只做保存的临时 orbd（见 keeper.go）。
	FeatureArchiveKeeper = "archive-keeper"
	// WorkspaceBytesHeader 是 GET /workspace/export 的应答头：要保存的内容的字节数。
	WorkspaceBytesHeader = "X-Oryn-Archive-Bytes"
)

// IncompleteError 表示来源有不能完整保存的内容，或开始保存之后又有变化。
type IncompleteError struct{ Report apigen.WorkspaceArchiveReport }

func (e *IncompleteError) Error() string {
	if len(e.Report.Issues) == 0 {
		return "the orb did not confirm that everything was saved"
	}
	is := e.Report.Issues[0]
	msg := fmt.Sprintf("%s (%s)", is.Path, is.Reason)
	if n := e.Report.IssueCount; n > 1 {
		msg += fmt.Sprintf(" and %d more", n-1)
	}
	return msg
}

// ReadReport 解出 orbd 的完整性检查。只认自己支持的版本、且问题清单明确给出：缺字段不等于没有问题。
func ReadReport(raw []byte) (apigen.WorkspaceArchiveReport, error) {
	var rep apigen.WorkspaceArchiveReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return rep, fmt.Errorf("workspace report: %w", err)
	}
	if rep.Version != fsarchive.Version || rep.Issues == nil {
		return rep, &IncompleteError{}
	}
	if rep.IssueCount > 0 || len(rep.Issues) > 0 {
		return rep, &IncompleteError{Report: rep}
	}
	return rep, nil
}

// OrbdError 是 orbd 本机 API 的非 2xx 应答（{code, message}；读不出时 Code 为 "failed"）。
type OrbdError struct {
	Status        int
	Code, Message string
}

func (e *OrbdError) Error() string {
	return fmt.Sprintf("orbd %d %s: %s", e.Status, e.Code, e.Message)
}

// orbdStatusError 读出非 2xx 应答的 {code, message} 并关闭响应体。
func orbdStatusError(resp *http.Response) error {
	defer resp.Body.Close()
	e := &OrbdError{Status: resp.StatusCode, Code: "failed"}
	var b struct{ Code, Message string }
	if raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)); json.Unmarshal(raw, &b) == nil && b.Code != "" {
		e.Code, e.Message = b.Code, b.Message
	}
	return e
}

// requireFeature 确认 orb 有已 hello 的 link 且声明了 feature：无 link → ErrOrbNotReady，未声明 → ErrOrbdOutdated。
// 不检查 orb 状态、不唤醒（调用方负责让 orb 可用）。
func (s *Service) requireFeature(orbID, feature string) error {
	l := s.currentLink(orbID)
	if l == nil || !l.helloSeen() {
		return fmt.Errorf("%w: orb %s has no link", ErrOrbNotReady, orbID)
	}
	if !slices.Contains(l.hello.Features, feature) {
		return ErrOrbdOutdated
	}
	return nil
}

// WorkspaceExport 发 GET /workspace/export?thread=…，返回 200 的流式应答（application/x-tar；调用方读完并关闭响应体，
// 读到错误就是中途失败了，原因由 WorkspaceExportFailure 取回）。来源有不能完整保存的内容时返回 *IncompleteError，
// 其它非 2xx 返回 *OrbdError。
func (s *Service) WorkspaceExport(ctx context.Context, orbID string, threads []string) (*http.Response, error) {
	resp, err := s.workspaceCall(ctx, orbID, http.MethodGet, "/workspace/export?"+url.Values{"thread": threads}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusConflict {
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return nil, err
		}
		if _, err = ReadReport(raw); err != nil {
			var inc *IncompleteError
			if errors.As(err, &inc) && len(inc.Report.Issues) > 0 {
				return nil, err
			}
		}
		resp.Body = io.NopCloser(bytes.NewReader(raw))
	}
	if resp.StatusCode/100 != 2 {
		return nil, orbdStatusError(resp)
	}
	return resp, nil
}

// WorkspaceExportFailure 取回上一次导出中途失败的原因（failure，见 ReadFailure）；orbd 没有记下失败时为 nil。
func (s *Service) WorkspaceExportFailure(ctx context.Context, orbID string) (failure, err error) {
	resp, err := s.workspaceCall(ctx, orbID, http.MethodGet, "/workspace/export/failure", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, resp.Body.Close()
	}
	if resp.StatusCode/100 != 2 {
		return nil, orbdStatusError(resp)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return ReadFailure(raw)
}

// ReadFailure 解出 orbd 记下的失败原因：保存途中有变化或读不了的内容还原成 *IncompleteError，其余是 *fsarchive.Failure。
func ReadFailure(raw []byte) (failure, err error) {
	f := &fsarchive.Failure{}
	if err := json.Unmarshal(raw, f); err != nil {
		return nil, fmt.Errorf("workspace export failure: %w", err)
	}
	if f.Issue == nil {
		return f, nil
	}
	return &IncompleteError{Report: apigen.WorkspaceArchiveReport{
		Version: fsarchive.Version, IssueCount: 1, Issues: []apigen.WorkspaceArchiveIssue{{Path: f.Issue.Path, Reason: f.Issue.Reason}},
	}}, nil
}

// WorkspaceUnchanged 发 POST /workspace/export/check：上次导出开始之后来源没有变化时返回 nil，有变化或不能确认时返回
// *IncompleteError。
func (s *Service) WorkspaceUnchanged(ctx context.Context, orbID string) error {
	resp, err := s.workspaceCall(ctx, orbID, http.MethodPost, "/workspace/export/check", nil)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return orbdStatusError(resp)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	_, err = ReadReport(raw)
	return err
}

func (s *Service) workspaceCall(ctx context.Context, orbID, method, path string, body io.Reader) (*http.Response, error) {
	if err := s.requireFeature(orbID, FeatureWorkspaceArchive); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/x-tar")
	}
	return s.Do(ctx, orbID, req)
}

// ErrHostDiskFull 表示 orb 所在机器的磁盘（有自己虚拟磁盘的 orb 则还包括那块虚拟磁盘）放不下要导入的内容。
var ErrHostDiskFull = errors.New("orbs: not enough free space where the orb runs")

// ErrHostInodesFull 表示 orb 的文件系统 inode 不够，建不了这么多文件。
var ErrHostInodesFull = errors.New("orbs: not enough free inodes where the orb runs")

// ImportOptions 是一次导入的参数。
type ImportOptions struct {
	Version int  // 归档格式版本
	Check   bool // 只验收，文件内容不落盘（fsarchive.Request.Check）
	// Bytes 是预计要写出的字节数，Reserve 是写完后 orb 看到的文件系统仍要留下的可用空间：放不下就不开始，写的途中低于 Reserve 即停
	Bytes, Reserve int64
	Entries        int64 // 要建的文件与目录数，orb 的文件系统 inode 不够时不开始
}

// WorkspaceImport 把归档经 PUT /workspace/import 流给 orb（分块传输，长度未知）。body 读出错误时请求中止，此时返回的是传输错误，
// 调用方应以自己记下的读取错误为准。目标可能留下写了一半的内容，由调用方删掉那台 orb。磁盘放不下时返回 ErrHostDiskFull。
func (s *Service) WorkspaceImport(ctx context.Context, orbID string, opts ImportOptions, body io.Reader) (apigen.WorkspaceImportResult, error) {
	var res apigen.WorkspaceImportResult
	resp, err := s.workspaceCall(ctx, orbID, http.MethodPut, "/workspace/import?"+opts.Query(), body)
	if err != nil {
		return res, err
	}
	if resp.StatusCode/100 != 2 {
		return res, ImportError(orbdStatusError(resp))
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&res); err != nil {
		return res, fmt.Errorf("workspace/import on orb %s: decode result: %w", orbID, err)
	}
	return res, nil
}

// FeatureSessionRestore 是 orbd 接收写回的会话（PUT /workspace/sessions）的 hello 特性。
const FeatureSessionRestore = "session-restore"

// RestoreSessions 把 body（tar：`<线程 id>/<会话目录内的相对路径>`）写成 orb 上各线程的会话目录，返回会话引用了、orb 上却没有
// 的图片。整个流收完才替换，可以重来。
func (s *Service) RestoreSessions(ctx context.Context, orbID string, body io.Reader) (apigen.WorkspaceImportResult, error) {
	var res apigen.WorkspaceImportResult
	if err := s.requireFeature(orbID, FeatureSessionRestore); err != nil {
		return res, err
	}
	resp, err := s.workspaceCall(ctx, orbID, http.MethodPut, "/workspace/sessions", body)
	if err != nil {
		return res, err
	}
	if resp.StatusCode/100 != 2 {
		return res, ImportError(orbdStatusError(resp))
	}
	defer resp.Body.Close()
	return res, json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&res)
}

// PutBlob 把会话引用的一个附件放进 orb 的 ~/.omp/agent/blobs（目录由 orbd 在报告缺失时建好）。
func (s *Service) PutBlob(ctx context.Context, orbID, sha string, body io.Reader) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "/fs/file?"+url.Values{"path": {"~/.omp/agent/blobs/" + sha}}.Encode(), body)
	if err != nil {
		return err
	}
	resp, err := s.Do(ctx, orbID, req)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return orbdStatusError(resp)
	}
	return resp.Body.Close()
}

// Query 是 opts 对应的请求参数。
func (o ImportOptions) Query() string {
	q := url.Values{"version": {strconv.Itoa(o.Version)}, "bytes": {strconv.FormatInt(o.Bytes, 10)}, "entries": {strconv.FormatInt(o.Entries, 10)}, "reserve": {strconv.FormatInt(o.Reserve, 10)}}
	if o.Check {
		q.Set("check", "1")
	}
	return q.Encode()
}

// ImportError 把 orbd 报的磁盘不足换成 ErrHostDiskFull，其它错误原样返回。
func ImportError(err error) error {
	var oe *OrbdError
	if !errors.As(err, &oe) {
		return err
	}
	switch oe.Code {
	case "disk_full":
		return fmt.Errorf("%w: %s", ErrHostDiskFull, oe.Message)
	case "inodes_full":
		return fmt.Errorf("%w: %s", ErrHostInodesFull, oe.Message)
	}
	return err
}

// HostDisk 是 orb 所在机器的磁盘。
type HostDisk struct {
	// VM 为真时 orb 是虚拟机（firecracker），用自己的虚拟磁盘，从里面看不到宿主机的可用空间。
	VM bool
	// Free 是 provider 在 SampledAt（毫秒）上报的可用字节数，已计入镜像文件所在的外层文件系统；没有上报时为 -1。
	Free, SampledAt int64
}

// WorkspaceHostDisk 返回 orb 所在机器的磁盘。
func (s *Service) WorkspaceHostDisk(ctx context.Context, orbID string) (HostDisk, error) {
	d := HostDisk{Free: -1}
	o, err := s.st.Q.GetOrb(ctx, orbID)
	if err != nil {
		return d, err
	}
	p, err := s.st.Q.GetProvider(ctx, o.ProviderID)
	if err != nil {
		return d, err
	}
	d.VM = p.Driver == "firecracker"
	var m apigen.ProviderHostMetrics
	if json.Unmarshal([]byte(p.HostMetrics), &m) == nil && m.DiskAvailableBytes != nil {
		d.Free, d.SampledAt = *m.DiskAvailableBytes, m.SampledAt
	}
	return d, nil
}
