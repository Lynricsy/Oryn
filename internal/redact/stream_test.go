package redact

import (
	"encoding/base64"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	tokenA = "zqTok-7Hf3Kd9LmPq2"
	phrase = "correct horse 电池 staple 42"
)

var pem = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\nx9\nQ2FuYXJ5S2V5TGluZVR3bzEyMzQ1Njc4\n-----END PRIVATE KEY-----"

// 不论在哪里切段，已放出的文本拼起来都不含密钥的任何 6 字节片段，并且是整段脱敏结果的前缀。
func TestStreamNeverReleasesPartOfASecret(t *testing.T) {
	key := []byte("k")
	old := "zqOld-Pw8Rt5Yn1Xc4"
	r := New([]Value{{"a", tokenA}, {"p", phrase}, {"k", pem}}).WithRetired(key, []Retired{{ID: "o", Prints: Fingerprints(key, old)}})
	text := "先看 " + tokenA + " 再看 " + phrase + " 完。\nAuthorization: Bearer abcdefghijklmnopqrstuvwxyz0123 ok\n" +
		pem + "\n旧的 " + old + "，" + url.QueryEscape(phrase) + " https://u:" + tokenA + "@h/ 结尾 "
	want := r.Text(text)
	for _, s := range []string{tokenA, phrase, old, "MIIEvQ", "abcdefghij"} {
		require.NotContains(t, want, s)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 300 {
		st, got := r.Stream(), ""
		for i := 0; i < len(text); {
			n := min(len(text)-i, 1+rng.IntN(9))
			got += st.Write(text[i : i+n])
			i += n
			require.True(t, strings.HasPrefix(want, got), "放出的内容与整段脱敏不一致：%q", got)
		}
		require.Greater(t, len(got), len(want)/2)
	}
}

func TestRetiredValues(t *testing.T) {
	key := []byte("server")
	prints := Fingerprints(key, tokenA)
	require.NotEmpty(t, prints)
	r := New(nil).WithRetired(key, []Retired{{ID: "old", Prints: prints}})
	b64 := base64.StdEncoding.EncodeToString([]byte("xy" + tokenA + "z"))
	for _, s := range []string{"x" + tokenA + "y", `{"a":"` + tokenA + `"}`} {
		assert.NotContains(t, r.Text(s), tokenA)
	}
	assert.Contains(t, r.Text(b64), "[REDACTED:old]")
	assert.Equal(t, "普通内容 "+tokenA[1:], r.Text("普通内容 "+tokenA[1:]))
	// 服务器密钥换了，旧指纹认不出任何东西
	assert.Contains(t, New(nil).WithRetired([]byte("other"), []Retired{{ID: "old", Prints: prints}}).Text(tokenA), tokenA)
	assert.Empty(t, Fingerprints(key, "short12"))
}

func TestEncodedForms(t *testing.T) {
	r := New([]Value{{"a", tokenA}})
	for _, pre := range []string{"", "a", "ab", "abc"} {
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawURLEncoding} {
			assert.Contains(t, r.Text(enc.EncodeToString([]byte(pre+tokenA+"\n"))), "[REDACTED:a]")
		}
	}
}

func TestTruncatedSecrets(t *testing.T) {
	r := New([]Value{{"a", tokenA}, {"db", "postgres://app:Pw9@db.internal/main"}})
	for in, want := range map[string]string{
		"k=" + tokenA[:9] + "…":                      "k=[REDACTED:a]…",
		"k=" + tokenA[:9] + "[...12ch elided...] ok": "k=[REDACTED:a][...12ch elided...] ok",
		"k=" + tokenA[:13]:                           "k=[REDACTED:a]",
		"…" + tokenA[6:] + " ok":                     "…[REDACTED:a] ok",
		"[...12ch elided...]" + tokenA[8:]:           "[...12ch elided...][REDACTED:a]",
		"连接 postgres...":                             "连接 postgres...",
		"用的是 postgres":                               "用的是 postgres",
		"k=" + tokenA[:7] + "…":                      "k=" + tokenA[:7] + "…",
	} {
		assert.Equal(t, want, r.Text(in), in)
	}
}

func TestWithKeepsAndRelabels(t *testing.T) {
	r := New([]Value{{"a", tokenA}, {"b", "zqOther-55xx77"}}).With("credential", func(id, _ string) bool { return id == "a" })
	assert.Equal(t, tokenA+" [REDACTED:credential]", r.Text(tokenA+" zqOther-55xx77"))
}
