package redact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// 多行密钥，多数行短到单独出现时认不出来。
var multiKey = []string{"key-v1:", "ab12cd34", "ef56gh78", "ij90kl12", "mn34op56", "}"}

func diffRedactor() *Redactor {
	return New([]Value{{ID: "k", Secret: strings.Join(multiKey, "\n")}, {ID: "t", Secret: "single-line-secret-1"}})
}

func prefixed(p string, lines ...string) string {
	return p + strings.Join(lines, "\n"+p) + "\n"
}

func TestDiffMasksMultilineSecrets(t *testing.T) {
	k := multiKey
	for name, c := range map[string]struct{ in, want string }{
		"整段新增": {"@@ -0,0 +1,8 @@\n+a\n" + prefixed("+", k...) + "+b\n",
			"@@ -0,0 +1,8 @@\n+a\n" + strings.Repeat("+[REDACTED:k]\n", 6) + "+b\n"},
		"增删混排：旧侧是完整的密钥": {"@@ -1,8 +1,8 @@\n a\n " + k[0] + "\n-" + k[1] + "\n-" + k[2] + "\n+new1\n+new2\n " + k[3] + "\n " + k[4] + "\n " + k[5] + "\n z\n",
			"@@ -1,8 +1,8 @@\n a\n [REDACTED:k]\n-[REDACTED:k]\n-[REDACTED:k]\n+new1\n+new2\n [REDACTED:k]\n [REDACTED:k]\n [REDACTED:k]\n z\n"},
		"hunk 从密钥中间开始、在中间结束": {"@@ -3,3 +3,3 @@ " + k[0] + "\n " + k[2] + "\n-" + k[3] + "\n+x\n " + k[4] + "\n",
			"@@ -3,3 +3,3 @@\n [REDACTED:k]\n-[REDACTED:k]\n+x\n [REDACTED:k]\n"},
		"只露出前半段":     {"@@ -1 +1,3 @@\n a\n" + prefixed("+", k[:2]...), "@@ -1 +1,3 @@\n a\n+[REDACTED:k]\n+[REDACTED:k]\n"},
		"只露出后半段":     {"@@ -5,3 +5,3 @@\n " + k[4] + "\n " + k[5] + "\n-a\n+b\n", "@@ -5,3 +5,3 @@\n [REDACTED:k]\n [REDACTED:k]\n-a\n+b\n"},
		"单独一个常见的行不算": {"@@ -5,2 +5,2 @@\n }\n-a\n+b\n", "@@ -5,2 +5,2 @@\n }\n-a\n+b\n"},
		"组合 diff": {"@@@ -1,2 -1,2 +1,8 @@@ ctx\n  a\n" + prefixed("++", k...) + "- b\n",
			"@@@ -1,2 -1,2 +1,8 @@@\n  a\n" + strings.Repeat("++[REDACTED:k]\n", 6) + "- b\n"},
		"文件头、单行密钥与下一个 hunk": {"--- a/single-line-secret-1\n+++ b/x\n@@ -1 +1 @@\n--- single-line-secret-1\n+ok\n\\ No newline at end of file\n@@ -9 +9 @@ single-line-se\n-a\n+ghp_A1b2C3d4E5f6A1b2C3d4E5f6A1b2C3d4E5f6",
			"--- a/[REDACTED:t]\n+++ b/x\n@@ -1 +1 @@\n--- [REDACTED:t]\n+ok\n\\ No newline at end of file\n@@ -9 +9 @@\n-a\n+[REDACTED:credential]"},
		"index 行的原文哈希": {"diff --git a/x b/x\nindex 780f465..e2a2c11 100644\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-index 780f465..e2a2c11\n+b\n",
			"diff --git a/x b/x\nindex … 100644\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-index 780f465..e2a2c11\n+b\n"},
		"新增的文件本身是补丁：内层前缀由 matchLines 认": {"@@ -0,0 +1,6 @@\n" + prefixed("++", k...),
			"@@ -0,0 +1,6 @@\n++[REDACTED:k]\n" + strings.Repeat("+[REDACTED:k]\n", 5)},
		"新增的文件是 grep 输出": {"@@ -0,0 +1,6 @@\n+ 9|" + strings.Join(k, "\n+*10|") + "\n",
			"@@ -0,0 +1,6 @@\n+ 9|[REDACTED:k]\n" + strings.Repeat("+[REDACTED:k]\n", 5)},
		"私钥块只露出尾部": {"@@ -9,4 +9,3 @@\n AbCdEfGh\n IjKl==\n -----END RSA PRIVATE KEY-----\n-a\n",
			"@@ -9,4 +9,3 @@\n [REDACTED:credential]\n [REDACTED:credential]\n [REDACTED:credential]\n-a\n"},
	} {
		r := diffRedactor()
		assert.Equal(t, c.want, r.Diff(c.in), name)
		// Text 自己也认单一的 + / - 前缀：与 Diff 先后都做时，占位符不再被遮一次，遮住的也不会露出来
		assert.Equal(t, c.want, r.Text(c.want), "%s：Diff 之后再 Text", name)
		twice := r.Diff(r.Text(c.in))
		for _, plain := range append([]string{"single-line-se", "AbCdEfGh"}, k[:5]...) {
			assert.NotContains(t, twice, plain, "%s：Text 之后再 Diff", name)
		}
	}
	assert.Equal(t, "@@ -1 +1 @@ ctx\n", (*Redactor)(nil).Diff("@@ -1 +1 @@ ctx\n"), "不需要脱敏的调用方原样返回")
}

// 跨行的命中不改变行数，前后各行的行号不变。
func TestLinesKeepsLineCount(t *testing.T) {
	in := "a\n  " + strings.Join(multiKey, "\r\n  ") + "\nb\n-----BEGIN PRIVATE KEY-----\nAbC\n\nDeF\n-----END PRIVATE KEY-----\nc\n"
	const cred = "[REDACTED:credential]\n"
	want := "a\n  " + strings.Repeat("[REDACTED:k]\n", 6) + "b\n" + cred + cred + "\n" + cred + cred + "c\n"
	assert.Equal(t, want, diffRedactor().Lines(in))
}
