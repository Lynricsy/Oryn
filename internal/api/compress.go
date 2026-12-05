package api

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

const compressMinBytes = 1024

var gzipWriterPool = sync.Pool{
	New: func() any {
		// BestSpeed 在 JSON / JS / CSS 上保留 >94% 压缩率，同时将 CPU 开销降至默认级别约 1/3。
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

// compressMiddleware 为支持 gzip 的客户端透明压缩体积 ≥1 KiB 的文本/JSON/静态脚本与 WASM 响应；
// 自动跳过 HEAD、Range、WebSocket Upgrade、SSE 流式响应、已有 Content-Encoding 及图片/字体等已压缩媒体。
func compressMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead ||
			r.Header.Get("Upgrade") != "" ||
			r.Header.Get("Range") != "" ||
			!acceptsGzip(r.Header.Values("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.close()
		next.ServeHTTP(gw, r)
	})
}

func acceptsGzip(values []string) bool {
	for _, raw := range values {
		for part := range strings.SplitSeq(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			enc, params, _ := strings.Cut(part, ";")
			enc = strings.TrimSpace(enc)
			if !strings.EqualFold(enc, "gzip") {
				continue
			}
			if !qValueZero(params) {
				return true
			}
		}
	}
	return false
}

func qValueZero(params string) bool {
	for p := range strings.SplitSeq(params, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
			q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			return err == nil && q <= 0
		}
	}
	return false
}

func isCompressibleContentType(ct string) bool {
	if ct == "" {
		return false
	}
	mimeType, _, _ := strings.Cut(ct, ";")
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	if mimeType == "text/event-stream" {
		return false
	}
	if strings.HasPrefix(mimeType, "text/") {
		return true
	}
	switch mimeType {
	case "application/json",
		"application/javascript",
		"application/x-javascript",
		"application/wasm",
		"application/manifest+json",
		"application/xml",
		"application/xhtml+xml",
		"image/svg+xml":
		return true
	default:
		return strings.HasSuffix(mimeType, "+json") || strings.HasSuffix(mimeType, "+xml")
	}
}

type gzipResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	decided     bool
	compressing bool
	buf         bytes.Buffer
	gz          *gzip.Writer
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.status = code
	g.wroteHeader = true
	// 无实体状态码立刻透传，不等待缓冲。
	if (code >= 100 && code < 200) || code == http.StatusNoContent || code == http.StatusNotModified {
		g.decided = true
		g.ResponseWriter.WriteHeader(code)
	}
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.status = http.StatusOK
		g.wroteHeader = true
	}
	if !g.decided {
		// 尽早判定不可压缩或已编码响应，避免无谓拷贝。
		h := g.Header()
		if h.Get("Content-Encoding") != "" {
			g.startRaw()
		} else {
			ct := h.Get("Content-Type")
			if ct != "" && !isCompressibleContentType(ct) {
				g.startRaw()
			} else if g.buf.Len()+len(p) < compressMinBytes {
				return g.buf.Write(p)
			} else {
				if ct == "" {
					// 结合已有缓冲嗅探类型
					sample := p
					if g.buf.Len() > 0 {
						tmp := make([]byte, 0, min(512, g.buf.Len()+len(p)))
						tmp = append(tmp, g.buf.Bytes()...)
						need := 512 - len(tmp)
						if need > 0 {
							tmp = append(tmp, p[:min(need, len(p))]...)
						}
						sample = tmp
					}
					ct = http.DetectContentType(sample)
					h.Set("Content-Type", ct)
				}
				if isCompressibleContentType(ct) {
					if err := g.startGzip(); err != nil {
						return 0, err
					}
				} else {
					g.startRaw()
				}
			}
		}
	}
	if g.compressing {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) startRaw() {
	g.decided = true
	g.compressing = false
	if g.wroteHeader {
		g.ResponseWriter.WriteHeader(g.status)
	}
	if g.buf.Len() > 0 {
		_, _ = g.ResponseWriter.Write(g.buf.Bytes())
		g.buf.Reset()
	}
}

func (g *gzipResponseWriter) startGzip() error {
	g.decided = true
	g.compressing = true
	h := g.Header()
	h.Del("Content-Length")
	h.Del("Accept-Ranges")
	h.Set("Content-Encoding", "gzip")
	addVary(h, "Accept-Encoding")
	if etag := h.Get("ETag"); etag != "" && !strings.HasPrefix(etag, "W/") {
		h.Set("ETag", "W/"+etag)
	}
	g.ResponseWriter.WriteHeader(g.status)
	gw := gzipWriterPool.Get().(*gzip.Writer)
	gw.Reset(g.ResponseWriter)
	g.gz = gw
	if g.buf.Len() > 0 {
		_, err := g.gz.Write(g.buf.Bytes())
		g.buf.Reset()
		return err
	}
	return nil
}

func addVary(h http.Header, token string) {
	for _, v := range h.Values("Vary") {
		for part := range strings.SplitSeq(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	h.Add("Vary", token)
}

func (g *gzipResponseWriter) Flush() {
	if !g.decided {
		// 未满阈值就 Flush（例如 SSE / 长流式响应）：保持未压缩并立即下发。
		if !g.wroteHeader {
			g.status = http.StatusOK
			g.wroteHeader = true
		}
		g.startRaw()
	} else if g.compressing && g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := g.ResponseWriter.(http.Hijacker); ok {
		g.decided = true
		return hj.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

func (g *gzipResponseWriter) close() {
	if !g.decided {
		if g.wroteHeader {
			g.ResponseWriter.WriteHeader(g.status)
		}
		if g.buf.Len() > 0 {
			_, _ = g.ResponseWriter.Write(g.buf.Bytes())
			g.buf.Reset()
		}
		return
	}
	if g.compressing && g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		gzipWriterPool.Put(g.gz)
		g.gz = nil
	}
}
