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

// 同一个值的其他等价写法：JSON 的 \u003c、\/，百分号编码的小写与 %20，多行值带行号、换缩进或换成 CRLF。
func TestRedactorEquivalentForms(t *testing.T) {
	const multi = "user = synthetic admin\npw=x1\n\n  token = quartz lantern 4471 meadow\n}"
	r := New([]Value{
		{ID: "html", Secret: "a<b>&c/Synth\"9"},
		{ID: "spaced", Secret: "synthetic pass/word 7&x"},
		{ID: "emoji", Secret: "syn-🦊-密钥-01"},
		{ID: "pin", Secret: "49/7"},
		{ID: "multi", Secret: multi},
		{ID: "pem", Secret: "-----BEGIN SYNTHETIC BLOCK-----\nshort1\n====================\n-----END SYNTHETIC BLOCK-----"},
	})
	numbered := func(sep, eol string) string {
		var b strings.Builder
		for i, line := range strings.Split(multi, "\n") {
			fmt.Fprintf(&b, "%6d%s%s%s", i+9, sep, line, eol)
		}
		return b.String()
	}
	for name, c := range map[string][2]string{
		"Go 的 HTML 转义":       {`{"p":"a\u003cb\u003e\u0026c/Synth\"9"}`, `{"p":"[REDACTED:html]"}`},
		"大写十六进制与 \\/":        {`"x a\u003Cb\u003E\u0026c\/Synth\u00229 y"`, `"x [REDACTED:html] y"`},
		"只转义斜杠":              {`a<b>&c\/Synth"9!`, `[REDACTED:html]!`},
		"百分号编码小写":            {"?q=a%3cb%3e%26c%2fSynth%229&z", "?q=[REDACTED:html]&z"},
		"百分号编码大小写混用":         {"a%3Cb%3e%26c/Synth%229", "[REDACTED:html]"},
		"空格写成 %20":           {"u=synthetic%20pass%2Fword%207%26x;", "u=[REDACTED:spaced];"},
		"空格写成加号且小写":          {"u=synthetic+pass%2fword+7%26x;", "u=[REDACTED:spaced];"},
		"非 ASCII 的 \\u 与代理对": {`"syn-\ud83e\udd8a-\u5bc6\u94a5-01"`, `"[REDACTED:emoji]"`},
		"非 ASCII 的百分号编码":     {"syn-%f0%9f%a6%8a-%E5%AF%86%e9%92%a5-01", "[REDACTED:emoji]"},
		"短值转义后独立成词":          {`"a\n49\/7"`, `"a\n[REDACTED:pin]"`},
		"短值转义后在单词里":          {`x49\/7 49\/78`, `x49\/7 49\/78`},
		"多行整段":               {"<" + multi + ">", "<[REDACTED:multi]>"},
		"多行整段 CRLF":          {strings.ReplaceAll(multi, "\n", "\r\n") + "\r\nz", "[REDACTED:multi]\r\nz"},
		"多行带行号 制表":           {numbered("\t", "\n"), "     9\t[REDACTED:multi]\n"},
		"多行带行号 冒号与 CRLF":     {numbered(":", "\r\n"), "     9:[REDACTED:multi]\r\n"},
		"多行带行号 竖线，嵌在 JSON 里": {strings.ReplaceAll(numbered("|", "\n"), "\n", `\n`), `     9|[REDACTED:multi]\n`},
		"多行里含空格的一行":          {"4: token = quartz lantern 4471 meadow", "4: [REDACTED:multi]"},
		"多行里太短、太常见的行":        {"pw=x1 }\n}\n\nshort1\n====================\n-----END SYNTHETIC BLOCK-----", "pw=x1 }\n}\n\nshort1\n====================\n-----END SYNTHETIC BLOCK-----"},
		"首行相同、后面不同":          {"-----BEGIN SYNTHETIC BLOCK-----\nother", "-----BEGIN SYNTHETIC BLOCK-----\nother"},
		"解不开的转义原样保留":         {`C:\q\u00zz 100% %zz \`, `C:\q\u00zz 100% %zz \`},
		"没有命中时转义原样保留":        {`\u003ctag\u003e a%20b \/`, `\u003ctag\u003e a%20b \/`},
	} {
		assert.Equal(t, c[1], r.Text(c[0]), name)
	}
}

func TestRedactorRawJSON(t *testing.T) {
	r := New([]Value{{ID: "deploy", Secret: fakeValue}, {ID: "pin", Secret: "49171234"}, {ID: "quoted", Secret: `pa"ss\word`}})
	for name, c := range map[string][2]string{
		"没有密钥时逐字节不变":  {`{ "b": "x < y",  "a": 1.0 }`, `{ "b": "x < y",  "a": 1.0 }`},
		"保留键的顺序与空白":   {`{"b": "x ` + fakeValue + `", "a": 1}`, `{"b": "x [REDACTED:deploy]", "a": 1}`},
		"数字就是密钥":      {`{"b":49171234,"a":"<"}`, `{"a":"<","b":"[REDACTED:pin]"}`},
		"转义过的值":       {`{"a":"pa\"ss\\word"}`, `{"a":"[REDACTED:quoted]"}`},
		"值里再嵌一层 JSON": {`{"a":"{\"b\":\"pa\\\"ss\\\\word\"}"}`, `{"a":"{\"b\":\"[REDACTED:quoted]\"}"}`},
		"解码后才认得的格式":   {`{"a":"\u0067` + fakeGH[1:] + `"}`, `{"a":"[REDACTED:credential]"}`},
		"不是 JSON":     {`{"a": ` + fakeValue, `{"a": [REDACTED:deploy]`},
		"空":           {``, ``},
	} {
		got, changed := r.RawJSON(json.RawMessage(c[0]))
		assert.Equal(t, c[1], string(got), name)
		assert.Equal(t, c[0] != c[1], changed, name)
	}
	got, changed := (*Redactor)(nil).RawJSON(json.RawMessage(fakeGH))
	assert.Equal(t, fakeGH, string(got))
	assert.False(t, changed)
}

func TestRedactorJSONKeys(t *testing.T) {
	v, err := New([]Value{{ID: "deploy", Secret: fakeValue}, {ID: "deploy", Secret: "other-" + fakeValue}}).JSON(map[string]any{
		"k " + fakeValue: map[string]any{fakeValue: 1, "other-" + fakeValue: 2, "plain": 3},
	})
	require.NoError(t, err)
	b, err := json.Marshal(v)
	require.NoError(t, err)
	assert.JSONEq(t, `{"k [REDACTED:deploy]":{"[REDACTED:deploy]":1,"[REDACTED:deploy]#2":2,"plain":3}}`, string(b))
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
