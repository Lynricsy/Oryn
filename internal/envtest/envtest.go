// Package envtest 是测试里检查子进程环境的断言。子进程常继承宿主环境（开发机、orb、CI 里都可能有真实密钥），
// testify 的 Contains / NotContains / Equal 失败时会把整个 map 或切片连值一起打印。这里的断言失败时只报变量名与差异类别，
// 从不输出任何变量的值。
package envtest

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// T 是断言需要的 testing.TB 子集。
type T interface {
	Helper()
	Errorf(format string, args ...any)
}

// Parse 把 KEY=VALUE 列表解成 map（同名取最后一个，与 exec.Cmd 一致；没有等号或名字为空的忽略）。
func Parse(kvs []string) map[string]string {
	env := make(map[string]string, len(kvs))
	for _, kv := range kvs {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			env[k] = v
		}
	}
	return env
}

// Present 要求设置了 key。
func Present(t T, env map[string]string, key string, note ...string) bool {
	t.Helper()
	if _, ok := env[key]; !ok {
		t.Errorf("环境缺少变量 %s%s", key, suffix(note))
		return false
	}
	return true
}

// Absent 要求没有设置 key（设成空串也不行）。
func Absent(t T, env map[string]string, key string, note ...string) bool {
	t.Helper()
	if _, ok := env[key]; ok {
		t.Errorf("环境多出变量 %s%s", key, suffix(note))
		return false
	}
	return true
}

// Equal 要求 key 的值等于 want；没有设置按空串算。
func Equal(t T, env map[string]string, key, want string, note ...string) bool {
	t.Helper()
	got, ok := env[key]
	switch {
	case got == want:
		return true
	case !ok:
		t.Errorf("环境缺少变量 %s%s", key, suffix(note))
	default:
		t.Errorf("变量 %s 的值与预期不同（值不输出）%s", key, suffix(note))
	}
	return false
}

// EqualAll 要求 got 与 want 完全一致。
func EqualAll(t T, want, got map[string]string, note ...string) bool {
	t.Helper()
	var missing, extra, changed []string
	for k, v := range want {
		if g, ok := got[k]; !ok {
			missing = append(missing, k)
		} else if g != v {
			changed = append(changed, k)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			extra = append(extra, k)
		}
	}
	if len(missing)+len(extra)+len(changed) == 0 {
		return true
	}
	t.Errorf("环境与预期不同（值不输出）：缺少 %s；多出 %s；值不同 %s%s", names(missing), names(extra), names(changed), suffix(note))
	return false
}

// NoneContain 要求没有任何变量的名字或值含有 subs 里的任何一个子串。
func NoneContain(t T, env map[string]string, subs ...string) bool {
	t.Helper()
	ok := true
	for _, sub := range subs {
		var inName, inValue []string
		for k, v := range env {
			switch {
			case strings.Contains(k, sub):
				inName = append(inName, k)
			case strings.Contains(v, sub):
				inValue = append(inValue, k)
			}
		}
		if len(inName)+len(inValue) > 0 {
			ok = false
			t.Errorf("环境里不应出现 %q（值不输出）：名字含它的变量 %s；值含它的变量 %s", sub, names(inName), names(inValue))
		}
	}
	return ok
}

// hostVars 是 Isolate 保留的变量：找得到程序、临时目录与账号（含 Windows 的），以及覆盖率输出。
var hostVars = []string{"PATH", "HOME", "TMPDIR", "TMP", "TEMP", "USERPROFILE", "SYSTEMROOT", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "TZ", "GOCOVERDIR"}

// Isolate 在测试期间摘掉本进程里 hostVars 以外的全部环境变量，结束后恢复。被测代码会让子进程继承本进程环境时用它，
// 结果就不随宿主（开发机、orb、CI）注入的变量而变，宿主的密钥也进不了测试起的进程。不能用于并行测试。
func Isolate(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "" || slices.Contains(hostVars, k) {
			continue
		}
		t.Setenv(k, "") // 登记恢复原值；并行测试在这里 panic
		if err := os.Unsetenv(k); err != nil {
			t.Fatalf("摘掉环境变量 %s：%v", k, err)
		}
	}
}

func names(keys []string) string {
	slices.Sort(keys)
	return "[" + strings.Join(keys, " ") + "]"
}

func suffix(note []string) string {
	if len(note) == 0 {
		return ""
	}
	return "：" + strings.Join(note, " ")
}
