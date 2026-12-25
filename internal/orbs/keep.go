package orbs

import (
	"context"
	"io"
	"net/http"
)

// FeatureSessionFiles 是 orbd 列出、读取会话附属文件的 hello 特性（GET /keep/files、/keep/file）。
const FeatureSessionFiles = "session-files"

// GET /keep/file 的应答头。
const (
	KeepSumHeader     = "X-Oryn-Sha256"
	KeepPartSumHeader = "X-Oryn-Part-Sha256"
	KeepFromHeader    = "X-Oryn-From"
	KeepSizeHeader    = "X-Oryn-Size"
)

// KeptFileRecord 是写回会话的 tar 里附属文件的 PAX 记录：其余条目是会话转录。
const KeptFileRecord = "ORYN.kept"

// FeatureKeepRepos 是 orbd 列出、打包与放回没推送代码的 hello 特性（/keep/repos*）。
const FeatureKeepRepos = "keep-repos"

// 写回会话的 tar 里另外两种条目：给 agent 的说明（没推送的代码各自怎么样了）；`<目录>/<线程 id>` 是没能写回的附属文件，
// JSON 字符串数组，相对会话目录。
const (
	RenewNoteEntry  = ".note"
	RenewSkippedDir = ".skipped"
)

// KeepCall 向 orbd 发一个 /keep/file(s) 读请求：不计用户交互，不唤醒 orb。2xx 与 304 照原样返回，其它返回 *OrbdError。
func (s *Service) KeepCall(ctx context.Context, orbID, path string, header http.Header) (*http.Response, error) {
	return s.keepCall(ctx, orbID, FeatureSessionFiles, http.MethodGet, path, header, nil)
}

// KeepRepos 向 orbd 发一个 /keep/repos* 请求，其余同 KeepCall。
func (s *Service) KeepRepos(ctx context.Context, orbID, method, path string, body io.Reader) (*http.Response, error) {
	return s.keepCall(ctx, orbID, FeatureKeepRepos, method, path, nil, body)
}

func (s *Service) keepCall(ctx context.Context, orbID, feature, method, path string, header http.Header, body io.Reader) (*http.Response, error) {
	if err := s.requireFeature(orbID, feature); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+orbID+path, body)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := s.Do(ctx, orbID, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotModified {
		return nil, orbdStatusError(resp)
	}
	return resp, nil
}
