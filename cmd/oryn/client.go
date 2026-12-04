package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// credentials 保存在 ~/.config/oryn/credentials.json（0600）。
type credentials struct {
	URL      string `json:"url"`
	Token    string `json:"token"`
	DeviceID string `json:"deviceId,omitempty"`
}

func credentialsPath() (string, error) {
	if p := os.Getenv("ORYN_CREDENTIALS"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "oryn", "credentials.json"), nil
}

func loadCredentials() (credentials, error) {
	var c credentials
	// orb 内或自动化场景可直接用环境变量
	if u, t := os.Getenv("ORYN_API_URL"), os.Getenv("ORYN_API_TOKEN"); u != "" && t != "" {
		return credentials{URL: u, Token: t}, nil
	}
	p, err := credentialsPath()
	if err != nil {
		return c, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, errors.New("尚未登录：先运行 `oryn login --url <服务器地址>`")
		}
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", p, err)
	}
	return c, nil
}

// accessTokenMode 报告 CLI 是否以访问令牌（`oat_`）调控制面：凭据（ORYN_API_URL + ORYN_API_TOKEN 优先，
// 否则 credentials.json）里的令牌是访问令牌。orb 内经 orbd.sock 时不用这份凭据，不算。
func accessTokenMode() bool {
	if inOrb() {
		return false
	}
	c, err := loadCredentials()
	return err == nil && isAccessToken(c.Token)
}

func saveCredentials(c credentials) error {
	p, err := credentialsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	// 只收紧默认的专用目录（~/.config/oryn）；ORYN_CREDENTIALS 指向的任意位置，其父目录可能是共享目录
	// （如 /tmp），不能改它的权限。凭据文件本身总是以 0600 写入。
	if os.Getenv("ORYN_CREDENTIALS") == "" {
		_ = os.Chmod(filepath.Dir(p), 0o700)
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	// 先写 0600 临时文件再改名：已有文件的宽松权限不会沿用
	tmp, err := os.CreateTemp(filepath.Dir(p), ".credentials-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// apiClient 是对控制面 REST API 的最小封装。
type apiClient struct {
	base  string
	token string
	http  *http.Client
}

// apiError 对应错误体 {code, message}。
type apiError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// Body 是原始错误体（带额外字段的错误，如 409 `DirInUseConflict` 的 `threadIds`）。
	Body []byte `json:"-"`
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%s (%d %s)", e.Message, e.Status, e.Code)
}

func newClient() (*apiClient, error) {
	c, err := loadCredentials()
	if err != nil {
		return nil, err
	}
	return &apiClient{base: strings.TrimSuffix(c.URL, "/"), token: c.Token, http: &http.Client{Timeout: 5 * time.Minute}}, nil
}

// do 发送请求；body 为 nil、[]byte/io.Reader（原样）或任意值（JSON 编码）；out 非 nil 时解码 JSON 响应。
func (c *apiClient) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	ct := ""
	switch b := body.(type) {
	case nil:
	case io.Reader:
		rd, ct = b, "application/octet-stream"
	case []byte:
		rd, ct = bytes.NewReader(b), "application/octet-stream"
	default:
		buf, err := json.Marshal(b)
		if err != nil {
			return err
		}
		rd, ct = bytes.NewReader(buf), "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return readAPIError(resp)
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// getRaw 发送 GET 并返回原始响应体（调用方负责关闭）；非 2xx 时把错误体 {code, message} 解成 apiError。
func (c *apiClient) getRaw(ctx context.Context, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		return nil, readAPIError(resp)
	}
	return resp.Body, nil
}

// postStream 以 JSON 体发送 POST 并返回原始响应体（调用方负责关闭），用于流式响应（如 box exec 的 NDJSON）。
// 不受 newClient 的 5 分钟总超时约束：用一个 Timeout 为 0 的 http.Client，传输层沿用 c.http.Transport；
// 非 2xx 时把错误体解成 apiError。
func (c *apiClient) postStream(ctx context.Context, path string, body any) (io.ReadCloser, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := (&http.Client{Transport: c.http.Transport}).Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		return nil, readAPIError(resp)
	}
	return resp.Body, nil
}

// readAPIError 读取错误响应体（至多 64KiB）；不是 {code, message} 时以原文作为消息。
func readAPIError(resp *http.Response) *apiError {
	e := &apiError{Status: resp.StatusCode}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	e.Body = b
	if json.Unmarshal(b, e) != nil || e.Message == "" {
		e.Message = strings.TrimSpace(string(b))
	}
	return e
}

// printJSON 以缩进 JSON 打印到 stdout。
func printJSON(v any) error { return printJSONTo(os.Stdout, v) }

// printJSONTo 以缩进 JSON 打印到 w。
func printJSONTo(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
