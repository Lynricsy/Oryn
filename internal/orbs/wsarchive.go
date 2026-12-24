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

// WorkspaceImport 把版本为 version 的归档经 PUT /workspace/import 流给 orb（分块传输，长度未知）。body 读出错误时请求中止，
// 此时返回的是传输错误，调用方应以自己记下的读取错误为准。目标可能留下写了一半的内容，由调用方删掉那台 orb。
func (s *Service) WorkspaceImport(ctx context.Context, orbID string, version int, body io.Reader) (apigen.WorkspaceImportResult, error) {
	var res apigen.WorkspaceImportResult
	resp, err := s.workspaceCall(ctx, orbID, http.MethodPut, "/workspace/import?version="+strconv.Itoa(version), body)
	if err != nil {
		return res, err
	}
	if resp.StatusCode/100 != 2 {
		return res, orbdStatusError(resp)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&res); err != nil {
		return res, fmt.Errorf("workspace/import on orb %s: decode result: %w", orbID, err)
	}
	return res, nil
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
