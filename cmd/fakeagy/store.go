package main

import (
	"bufio"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // 注册 "sqlite" 驱动（纯 Go）
)

func storePath(geminiDir, id string) string {
	return filepath.Join(geminiDir, "antigravity-cli", "conversations", id+".db")
}

func storeExists(geminiDir, id string) bool {
	if strings.ContainsAny(id, `/\`) || id == "" {
		return false
	}
	_, err := os.Stat(storePath(geminiDir, id))
	return err == nil
}

// createStore 建会话库（只有 gen_metadata 一张表）。
func createStore(geminiDir, id string) error {
	p := storePath(geminiDir, id)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", p)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS gen_metadata (idx INTEGER PRIMARY KEY, data BLOB NOT NULL)`)
	return err
}

// appendGenMetadata 追加一行，idx 取现有最大值加一（空表从 0 起）。
func appendGenMetadata(geminiDir, id string, g GenMetadata) error {
	data, err := genMetadataBlob(g)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", storePath(geminiDir, id))
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO gen_metadata (idx, data) SELECT COALESCE(MAX(idx), -1) + 1, ? FROM gen_metadata`, data)
	return err
}

// genMetadataBlob 编码 f1{ f4{ f2 输入, f3 输出, f4 缓存写, f5 缓存读, f9 思考 } }；Raw 非空时原样解 base64。
func genMetadataBlob(g GenMetadata) ([]byte, error) {
	if g.Raw != "" {
		return base64.StdEncoding.DecodeString(g.Raw)
	}
	var stats []byte
	for _, f := range []struct {
		num uint64
		v   uint64
	}{{2, g.Input}, {3, g.Output}, {4, g.CacheWrite}, {5, g.CacheRead}, {9, g.Thought}} {
		stats = appendVarint(appendVarint(stats, f.num<<3), f.v)
	}
	chat := appendBytesField(nil, 4, stats)
	return appendBytesField(nil, 1, chat), nil
}

func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func appendBytesField(b []byte, num uint64, payload []byte) []byte {
	b = appendVarint(b, num<<3|2)
	b = appendVarint(b, uint64(len(payload)))
	return append(b, payload...)
}

// runLogin 扮演 `agy acp --login`。
func runLogin(stdin io.Reader, stdout, stderr io.Writer, s *Script, geminiDir string) int {
	url := s.Login.URL
	if url == "" {
		url = "https://accounts.google.com/o/oauth2/v2/auth?client_id=fakeagy.apps.googleusercontent.com&response_type=code&scope=openid%20email&state=" + newUUID()
	}
	fmt.Fprintf(stdout, "Open the following link in your browser to sign in:\n\n  %s\n\nPaste the authorization code: ", url)
	line, err := bufio.NewReader(stdin).ReadString('\n')
	code := strings.TrimSpace(line)
	if code == "" {
		fmt.Fprintf(stderr, "Error: no authorization code (%v)\n", err)
		return 1
	}
	if code == cmpOr(s.Login.RejectCode, "bad-code") {
		fmt.Fprintln(stderr, "Error: invalid_grant: Malformed auth code.")
		return 1
	}
	if geminiDir == "" {
		home, _ := os.UserHomeDir()
		geminiDir = filepath.Join(home, ".gemini")
	}
	email := cmpOr(s.Login.Email, "owner@example.com")
	claims := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"email":%q,"sub":"fake-%s"}`, email, code)))
	tok := map[string]any{
		"auth_method": "consumer",
		"token": map[string]any{
			"access_token":  "fake-access-" + code,
			"refresh_token": "fake-refresh-" + code,
			"token_type":    "Bearer",
			"expiry":        time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		},
		"id_token": "e30." + claims + ".sig",
	}
	p := tokenPath(geminiDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	raw, _ := json.Marshal(tok)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	fmt.Fprintf(stdout, "\nSigned in as %s\n", email)
	return 0
}
