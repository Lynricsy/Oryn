package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 网络写入由 Discard 代替，保留生产环境的头部处理与压缩协商。
func BenchmarkJSONResponse(b *testing.B) {
	for _, size := range []int{80, 256 << 10} {
		payload := struct {
			Text string `json:"text"`
		}{strings.Repeat("a", size)}
		for _, encoding := range []string{"identity", "gzip"} {
			name := "small"
			if size > 1024 {
				name = "large"
			}
			b.Run(name+"/"+encoding, func(b *testing.B) {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				req.Header.Set("Accept-Encoding", encoding)
				h := compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					WriteJSON(w, http.StatusOK, payload)
				}))
				for b.Loop() {
					h.ServeHTTP(benchResponse{make(http.Header), io.Discard}, req)
				}
			})
		}
	}
}

type benchResponse struct {
	header http.Header
	io.Writer
}

func (w benchResponse) Header() http.Header { return w.header }
func (w benchResponse) WriteHeader(int)     {}
