package orbs

import (
	"context"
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

// RenewSkippedDir 是同一个 tar 里 `<目录>/<线程 id>` 条目的目录：没能写回的附属文件，JSON 字符串数组，相对会话目录。
const RenewSkippedDir = ".skipped"

// KeepCall 向 orbd 发一个 /keep/* 读请求：不计用户交互，不唤醒 orb。2xx 与 304 照原样返回，其它返回 *OrbdError。
func (s *Service) KeepCall(ctx context.Context, orbID, path string, header http.Header) (*http.Response, error) {
	if err := s.requireFeature(orbID, FeatureSessionFiles); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+orbID+path, nil)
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
