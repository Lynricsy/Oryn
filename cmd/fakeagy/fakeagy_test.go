package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func runWith(t *testing.T, script string, stdin string, args ...string) (int, string, string) {
	t.Helper()
	env := map[string]string{}
	if script != "" {
		p := filepath.Join(t.TempDir(), "script.json")
		require.NoError(t, os.WriteFile(p, []byte(script), 0o600))
		env["FAKEAGY_SCRIPT"] = p
	}
	var out, errb bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(stdin), &out, &errb, func(k string) string { return env[k] })
	return code, out.String(), errb.String()
}

func TestLogin(t *testing.T) {
	t.Parallel()
	gemini := t.TempDir()
	code, out, _ := runWith(t, `{"login":{"email":"me@example.com"}}`, "the-code\n", "acp", "--login", "--gemini-dir", gemini)
	require.Equal(t, 0, code)
	require.Regexp(t, regexp.MustCompile(`https://accounts\.google\.com/\S+`), out)
	require.Contains(t, out, "Signed in as me@example.com")
	raw, err := os.ReadFile(tokenPath(gemini))
	require.NoError(t, err)
	var tok struct {
		AuthMethod string `json:"auth_method"`
		Token      struct {
			RefreshToken string `json:"refresh_token"`
		} `json:"token"`
	}
	require.NoError(t, json.Unmarshal(raw, &tok))
	require.Equal(t, "consumer", tok.AuthMethod)
	require.Equal(t, "fake-refresh-the-code", tok.Token.RefreshToken)
	st, err := os.Stat(tokenPath(gemini))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	other := t.TempDir()
	code, _, errs := runWith(t, "", "bad-code\n", "acp", "--login", "--gemini-dir", other)
	require.Equal(t, 1, code)
	require.Contains(t, errs, "invalid_grant")
	code, _, _ = runWith(t, "", "", "acp", "--login", "--gemini-dir", other)
	require.Equal(t, 1, code)
	_, err = os.Stat(tokenPath(other))
	require.True(t, os.IsNotExist(err))
}

func TestUsageCommands(t *testing.T) {
	t.Parallel()
	code, out, _ := runWith(t, "", "", "usage")
	require.Equal(t, 0, code)
	var data struct {
		Groups []struct {
			Buckets []struct {
				RemainingFraction float64 `json:"remaining_fraction"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &data))
	require.InDelta(t, 0.75, data.Groups[0].Buckets[0].RemainingFraction, 1e-9)

	code, out, _ = runWith(t, `{"usage":{"groups":[]}}`, "", "-p", "/usage", "--output-format", "json")
	require.Equal(t, 0, code)
	require.JSONEq(t, `{"command":{"data":{"groups":[]}}}`, out)

	code, _, errs := runWith(t, `{"usageUnsupported":true}`, "", "usage")
	require.Equal(t, 2, code)
	require.Contains(t, errs, "unknown command")

	code, out, _ = runWith(t, `{"version":"1.6.0"}`, "", "--version")
	require.Equal(t, 0, code)
	require.Equal(t, "1.6.0\n", out)
}

func TestTurnPicker(t *testing.T) {
	t.Parallel()
	turns := []Turn{{Match: "tool", Times: 1, StopReason: "a"}, {Match: "tool", StopReason: "b"}, {Match: "", StopReason: "c"}}
	var p turnPicker
	require.Equal(t, "a", p.pick(turns, "use tool").StopReason)
	require.Equal(t, "b", p.pick(turns, "use tool").StopReason) // 第一个次数用完
	require.Equal(t, "c", p.pick(turns, "other").StopReason)
	var q turnPicker
	require.Equal(t, defaultTurn.Steps, q.pick([]Turn{{Match: "x"}}, "y").Steps)
}

// readVarint 是测试里的最小 protobuf 解码。
func readVarint(b []byte) (uint64, []byte) {
	var v uint64
	for i, c := range b {
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, b[i+1:]
		}
	}
	return 0, nil
}

func fields(t *testing.T, b []byte) map[uint64][]byte {
	t.Helper()
	out := map[uint64][]byte{}
	for len(b) > 0 {
		tag, rest := readVarint(b)
		require.NotNil(t, rest)
		switch tag & 7 {
		case 0:
			v, r := readVarint(rest)
			out[tag>>3] = []byte{byte(v)}
			b = r
		case 2:
			n, r := readVarint(rest)
			out[tag>>3] = r[:n]
			b = r[n:]
		default:
			t.Fatalf("意外的 wire type %d", tag&7)
		}
	}
	return out
}

func TestGenMetadataStore(t *testing.T) {
	t.Parallel()
	gemini := t.TempDir()
	require.NoError(t, createStore(gemini, "s1"))
	require.True(t, storeExists(gemini, "s1"))
	require.False(t, storeExists(gemini, "../s1"))
	require.NoError(t, appendGenMetadata(gemini, "s1", GenMetadata{Input: 100, Output: 20, CacheRead: 3, CacheWrite: 4, Thought: 5}))
	require.NoError(t, appendGenMetadata(gemini, "s1", GenMetadata{Raw: "AAEC"}))
	db, err := sql.Open("sqlite", storePath(gemini, "s1"))
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query(`SELECT idx, data FROM gen_metadata ORDER BY idx`)
	require.NoError(t, err)
	defer rows.Close()
	var got [][]byte
	var idxs []int
	for rows.Next() {
		var idx int
		var data []byte
		require.NoError(t, rows.Scan(&idx, &data))
		idxs = append(idxs, idx)
		got = append(got, data)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []int{0, 1}, idxs)
	stats := fields(t, fields(t, fields(t, got[0])[1])[4])
	require.Equal(t, map[uint64][]byte{2: {100}, 3: {20}, 4: {4}, 5: {3}, 9: {5}}, stats)
	require.Equal(t, []byte{0, 1, 2}, got[1])
}

func TestSplitRunes(t *testing.T) {
	t.Parallel()
	require.Equal(t, []string{"你好", "，世", "界"}, splitRunes("你好，世界", 2))
	require.Nil(t, splitRunes("", 3))
}
