package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// authGateway 模拟 `omp auth-gateway stdio`（记忆中转的 Core 网关）的 JSON 行协议：先报 ready，之后每行一个
// `{id, path, body}`，按 body.model（`provider/id`）在 $PI_CODING_AGENT_DIR/models.yml 里找 provider，原样转发给
// 它的 baseUrl（`api: anthropic-messages` 走 `/v1/messages` 与 x-api-key，其余走 `/chat/completions` 与 Bearer），
// 应答 `{id, status, body}`。不做协议转换：请求体里的思考档位等字段原样带给上游，由 e2e 的假上游断言。
func authGateway(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	raw, err := os.ReadFile(filepath.Join(getenv("PI_CODING_AGENT_DIR"), "models.yml"))
	if err != nil {
		fmt.Fprintln(stderr, "fakeomp auth-gateway:", err)
		return 2
	}
	var doc struct {
		Providers map[string]struct {
			BaseURL string `yaml:"baseUrl"`
			API     string `yaml:"api"`
			APIKey  string `yaml:"apiKey"`
		} `yaml:"providers"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		fmt.Fprintln(stderr, "fakeomp auth-gateway:", err)
		return 2
	}
	var mu sync.Mutex
	enc := json.NewEncoder(stdout)
	emit := func(v any) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(v)
	}
	emit(map[string]any{"ready": true, "version": fakeVersion})
	sc := bufio.NewScanner(stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 32<<20)
	var wg sync.WaitGroup
	for sc.Scan() {
		var req struct {
			ID   int64          `json:"id"`
			Body map[string]any `json:"body"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.Body == nil {
			continue
		}
		wg.Go(func() {
			fail := func(status int, msg string) {
				emit(map[string]any{"id": req.ID, "status": status, "body": map[string]any{"error": msg}})
			}
			sel, _ := req.Body["model"].(string)
			pk, id, _ := strings.Cut(sel, "/")
			prov, ok := doc.Providers[pk]
			if !ok {
				fail(http.StatusNotFound, "unknown provider "+pk)
				return
			}
			req.Body["model"] = id
			b, _ := json.Marshal(req.Body)
			url := strings.TrimSuffix(prov.BaseURL, "/") + "/chat/completions"
			if prov.API == "anthropic-messages" {
				url = strings.TrimSuffix(prov.BaseURL, "/") + "/v1/messages"
			}
			hr, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
			if err != nil {
				fail(http.StatusBadGateway, err.Error())
				return
			}
			hr.Header.Set("Content-Type", "application/json")
			if prov.API == "anthropic-messages" {
				hr.Header.Set("X-Api-Key", prov.APIKey)
			} else {
				hr.Header.Set("Authorization", "Bearer "+prov.APIKey)
			}
			resp, err := http.DefaultClient.Do(hr)
			if err != nil {
				fail(http.StatusBadGateway, err.Error())
				return
			}
			defer func() { _ = resp.Body.Close() }()
			body, _ := io.ReadAll(resp.Body)
			if !json.Valid(body) {
				fail(http.StatusBadGateway, "upstream returned non-JSON")
				return
			}
			emit(map[string]any{"id": req.ID, "status": resp.StatusCode, "body": json.RawMessage(body)})
		})
	}
	wg.Wait()
	return 0
}
