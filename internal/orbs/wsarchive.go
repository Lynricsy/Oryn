package orbs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 工作区归档（M39，docs/plan-m39.md 第 4 节）：orbd 本机 API 三条路由的薄封装，经 Do 在 fs 流上流式调用。
// 只做特性检查、拼请求与解析应答；归档的落盘、加密与状态机在 internal/wsarchive。

const (
	// FeatureWorkspaceArchive 是 M39 orbd 的 hello 特性：本机 API 有 /workspace/export、/workspace/import、
	// /workspace/inspect（沙箱只有后两条）。
	FeatureWorkspaceArchive = "workspace-archive"
	// WorkspaceManifestTrailer 是 GET /workspace/export 的 HTTP trailer：base64 的 manifest JSON（不含 treeEntries），
	// 读完响应体后在 resp.Trailer 里；完整的一份是 tar 最后一个条目 manifest.json。
	WorkspaceManifestTrailer = "X-Oryn-Archive-Manifest"
)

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

func workspaceQuery(threads []string, entries bool) string {
	q := url.Values{}
	for _, id := range threads {
		q.Add("thread", id)
	}
	if entries {
		q.Set("entries", "1")
	}
	return q.Encode()
}

// WorkspaceExport 发 GET /workspace/export?thread=…，返回 200 的流式应答（application/x-tar；调用方读完并关闭响应体，
// 之后 resp.Trailer 里有 WorkspaceManifestTrailer）。非 2xx 返回 *OrbdError。orbd 打包中途出错时会中止连接，
// 读响应体得到错误而不是 EOF。
func (s *Service) WorkspaceExport(ctx context.Context, orbID string, threads []string) (*http.Response, error) {
	if err := s.requireFeature(orbID, FeatureWorkspaceArchive); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/workspace/export?"+workspaceQuery(threads, false), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.Do(ctx, orbID, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, orbdStatusError(resp)
	}
	return resp, nil
}

// WorkspaceImport 把 tar 流 body 经 PUT /workspace/import 流给 orb（分块传输，长度未知）。body 读出错误时请求中止，
// orbd 把截断的流当 400 处理、不动目标；此时返回的是传输错误，调用方应以自己记下的读取错误为准。
func (s *Service) WorkspaceImport(ctx context.Context, orbID string, body io.Reader) (apigen.WorkspaceImportResult, error) {
	var res apigen.WorkspaceImportResult
	if err := s.requireFeature(orbID, FeatureWorkspaceArchive); err != nil {
		return res, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "/workspace/import", body)
	if err != nil {
		return res, err
	}
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := s.Do(ctx, orbID, req)
	if err != nil {
		return res, err
	}
	if resp.StatusCode/100 != 2 {
		return res, orbdStatusError(resp)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&res); err != nil {
		return res, fmt.Errorf("workspace/import on orb %s: decode result: %w", orbID, err)
	}
	return res, nil
}

// WorkspaceInspect 发 GET /workspace/inspect?thread=…[&entries=1]：entries 为真时结果带 treeEntries（逐项清单）。
func (s *Service) WorkspaceInspect(ctx context.Context, orbID string, threads []string, entries bool) (apigen.WorkspaceInspect, error) {
	var ins apigen.WorkspaceInspect
	if err := s.requireFeature(orbID, FeatureWorkspaceArchive); err != nil {
		return ins, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/workspace/inspect?"+workspaceQuery(threads, entries), nil)
	if err != nil {
		return ins, err
	}
	resp, err := s.Do(ctx, orbID, req)
	if err != nil {
		return ins, err
	}
	if resp.StatusCode/100 != 2 {
		return ins, orbdStatusError(resp)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&ins); err != nil {
		return ins, fmt.Errorf("workspace/inspect on orb %s: decode result: %w", orbID, err)
	}
	return ins, nil
}
