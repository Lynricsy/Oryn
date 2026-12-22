package envtest

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	helperEnv = "ENVTEST_HELPER"
	// marker 是合成的「密钥」：带换行与引号，按行截取或转义后打印也认得出。
	marker = "SYNTHMARK-1\n\"SYNTHMARK-2\""
)

// TestHelperFail 只在子进程里跑：对继承来的环境故意让每个断言失败。
func TestHelperFail(t *testing.T) {
	if os.Getenv(helperEnv) == "" {
		t.Skip("helper process only")
	}
	env := Parse(os.Environ())
	Present(t, env, "MISSING_VAR", "说明")
	Absent(t, env, "ABSENT_SECRET")
	Equal(t, env, "EQUAL_SECRET", "want")
	Equal(t, env, "UNSET_VAR", "want")
	EqualAll(t, map[string]string{"CHANGED_SECRET": "want", "EXPECTED_VAR": "x"}, env)
	NoneContain(t, env, "NAMED_", "SYNTHMARK-2")
}

// 断言失败时，`go test` 的完整输出里有相关变量名，没有任何变量的值。
func TestFailureOutputHasNamesOnly(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperFail$", "-test.v")
	cmd.Env = []string{"HOME=" + t.TempDir(), helperEnv + "=1"}
	secrets := []string{"ABSENT_SECRET", "EQUAL_SECRET", "CHANGED_SECRET", "EXTRA_SECRET", "NAMED_SECRET"}
	for _, k := range secrets {
		cmd.Env = append(cmd.Env, k+"="+marker)
	}
	b, err := cmd.CombinedOutput()
	out := string(b)
	var ee *exec.ExitError
	require.ErrorAs(t, err, &ee, "子进程里的断言应当失败")
	require.False(t, strings.Contains(out, "SYNTHMARK-1"), "输出里出现了变量的值")
	// NoneContain 会原样写出被查的子串，它由测试给出、不是变量的值；此外不得再出现
	assert.Equal(t, 1, strings.Count(out, "SYNTHMARK-2"), "输出里出现了变量的值")
	for _, k := range append(secrets, "MISSING_VAR", "UNSET_VAR", "EXPECTED_VAR") {
		assert.Contains(t, out, k)
	}
}

type recorder struct{ msgs []string }

func (*recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.msgs = append(r.msgs, fmt.Sprintf(format, args...))
}

func TestAssertions(t *testing.T) {
	env := Parse([]string{"A=1", "EMPTY=", "URL=http://x/?a=b", "A=2", "=C:=x", "junk"})
	require.Equal(t, map[string]string{"A": "2", "EMPTY": "", "URL": "http://x/?a=b"}, env)
	for name, c := range map[string]struct {
		fn   func(T) bool
		want string // 空 = 应当通过
	}{
		"有":      {func(r T) bool { return Present(r, env, "EMPTY") }, ""},
		"没有":     {func(r T) bool { return Absent(r, env, "B") }, ""},
		"空值也算有":  {func(r T) bool { return Absent(r, env, "EMPTY") }, "多出变量 EMPTY"},
		"相等":     {func(r T) bool { return Equal(r, env, "URL", "http://x/?a=b") }, ""},
		"未设置等于空": {func(r T) bool { return Equal(r, env, "B", "") }, ""},
		"全等": {func(r T) bool {
			return EqualAll(r, map[string]string{"A": "2", "EMPTY": "", "URL": "http://x/?a=b"}, env)
		}, ""},
		"差异分类": {func(r T) bool { return EqualAll(r, map[string]string{"A": "1", "B": "", "EMPTY": ""}, env) },
			"缺少 [B]；多出 [URL]；值不同 [A]"},
		"都不含":  {func(r T) bool { return NoneContain(r, env, "TOKEN") }, ""},
		"名字含有": {func(r T) bool { return NoneContain(r, env, "MPT") }, "名字含它的变量 [EMPTY]；值含它的变量 []"},
		"值含有":  {func(r T) bool { return NoneContain(r, env, "http") }, "名字含它的变量 []；值含它的变量 [URL]"},
	} {
		r := &recorder{}
		ok := c.fn(r)
		assert.Equal(t, c.want == "", ok, name)
		if c.want == "" {
			assert.Empty(t, r.msgs, name)
		} else if assert.Len(t, r.msgs, 1, name) {
			assert.Contains(t, r.msgs[0], c.want, name)
		}
	}
}

func TestIsolate(t *testing.T) {
	t.Setenv("ENVTEST_INJECTED", "synthetic")
	path := os.Getenv("PATH")
	t.Run("期间", func(t *testing.T) {
		Isolate(t)
		_, ok := os.LookupEnv("ENVTEST_INJECTED")
		assert.False(t, ok)
		assert.True(t, os.Getenv("PATH") == path, "PATH 保留")
	})
	assert.True(t, os.Getenv("ENVTEST_INJECTED") == "synthetic", "结束后恢复")
}
