package redact

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 以下凭据全部是合成值。
const (
	fakeValue = "Zq7-synthetic/val+91xKd"
	fakeGH    = "ghp_A1b2C3d4E5f6A1b2C3d4E5f6A1b2C3d4E5f6"
)

func TestRedactorValues(t *testing.T) {
	r := New([]Value{
		{ID: "deploy", Secret: fakeValue},
		{ID: "pin", Secret: "4917"},
		{ID: "tiny", Secret: "abc"},
		{ID: "quoted", Secret: "pa\"ss\\word\n-tail"},
		{ID: "multi", Secret: "first line is prose here\nMIIEsyntheticKeyBodyLine0001\nend"},
		{ID: "inner", Secret: "C3d4E5f6"},
	})
	for name, c := range map[string][2]string{
		"原文":        {"a " + fakeValue + " b", "a [REDACTED:deploy] b"},
		"嵌在单词里":     {"x" + fakeValue + "y", "x[REDACTED:deploy]y"},
		"紧邻两次":      {fakeValue + fakeValue, "[REDACTED:deploy][REDACTED:deploy]"},
		"百分号编码":     {"q=Zq7-synthetic%2Fval%2B91xKd&", "q=[REDACTED:deploy]&"},
		"JSON 转义":   {`{"p":"pa\"ss\\word\n-tail"}`, `{"p":"[REDACTED:quoted]"}`},
		"多行值的一行":    {"12:MIIEsyntheticKeyBodyLine0001", "12:[REDACTED:multi]"},
		"短值独立成词":    {"密码是4917，别外传", "密码是[REDACTED:pin]，别外传"},
		"短值在数字里":    {"共 149170 条，4917x", "共 149170 条，4917x"},
		"短值在转义换行后":  {`"a\n4917"`, `"a\n[REDACTED:pin]"`},
		"过短的值不参与":   {"abc abc", "abc abc"},
		"值是凭据的一部分":  {"t=" + fakeGH, "t=[REDACTED:inner]"},
		"只按格式":      {"AKIAABCDEFGHIJKLMNOP", "[REDACTED:credential]"},
		"转义换行后的令牌":  {`"out":"x\n` + fakeGH + `"`, `"out":"x\n[REDACTED:inner]"`},
		"URL 里的密码":  {"postgres://app:synthPass@db/x", "postgres://app:[REDACTED:credential]@db/x"},
		"没有结尾的 PEM": {"k -----BEGIN RSA PRIVATE KEY-----\nMIIE", "k [REDACTED:credential]"},
		"普通文本":      {"risk-assessment 与 https://a.b/c:d", "risk-assessment 与 https://a.b/c:d"},
	} {
		assert.Equal(t, c[1], r.Text(c[0]), name)
	}
}

func TestRedactorNilAndJSON(t *testing.T) {
	var off *Redactor
	assert.Equal(t, fakeGH, off.Text(fakeGH), "nil 不脱敏")

	v, err := New([]Value{{ID: "deploy", Secret: fakeValue}}).JSON(map[string]any{
		"n": int64(9007199254740993), "list": []struct {
			T string `json:"t"`
		}{{"x " + fakeValue}},
	})
	require.NoError(t, err)
	b, err := json.Marshal(v)
	require.NoError(t, err)
	assert.JSONEq(t, `{"n":9007199254740993,"list":[{"t":"x [REDACTED:deploy]"}]}`, string(b))
	assert.Contains(t, string(b), "9007199254740993", "大整数不丢精度")
}

func TestValueFormattingHidesSecret(t *testing.T) {
	v := Value{ID: "deploy", Secret: fakeValue}
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		assert.False(t, strings.Contains(fmt.Sprintf(f, []Value{v}), fakeValue), f)
	}
}
