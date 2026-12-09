package conv

import (
	"encoding/json"
	"testing"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCloakBuiltin(t *testing.T) {
	t.Parallel()
	c, err := NewCloaker(nil)
	require.NoError(t, err)
	tests := []struct {
		name, in, system, user string
	}{
		{"omp 首行", "You are omp's trusted coding assistant.\nMore.", "You are omp's coding assistant.\nMore.", ""},
		{"omp 首行大小写与空白", "you  are OMP’s\ttrusted coding assistant.", "you  are OMP’s coding assistant.", ""},
		{"RFC 2119 行（折行）", "RFC 2119 keywords: MUST, REQUIRED,\nSHOULD, RECOMMENDED, MAY, OPTIONAL.",
			"RFC 2119 key words: MUST, REQUIRED,\nSHOULD, RECOMMENDED, MAY, OPTIONAL.", ""},
		{"RFC 2119 行缺句号不改", "RFC 2119 keywords: MUST, REQUIRED, SHOULD, RECOMMENDED, MAY, OPTIONAL", "", ""},
		{"xd 文档句", "Read xd://<tool> for full docs + JSON schema before first use.",
			"Before using a device, read its full documentation and JSON schema at its xd:// address.", ""},
		{"Codex GPT-5（全范围）", "You are Codex, an agent based on GPT-5.", "You are Codex, an agent built on GPT-5.", "You are Codex, an agent built on GPT-5."},
		{"Hermes", "You are Hermes Agent, built by Nous Research.", "You're Hermes Agent, built by Nous Research.", ""},
		{"WorkBuddy 到句末", "This conversation is powered by gemini-4-carbon-high. Be kind.",
			"This conversation is powered by an AI model. Be kind.", "This conversation is powered by an AI model. Be kind."},
		{"WorkBuddy 到行尾（模型名带点）", "This conversation is powered by GLM-5.3 · AutoClaw\nNext",
			"This conversation is powered by an AI model.\nNext", "This conversation is powered by an AI model.\nNext"},
		{"计费头整行去掉", "x-anthropic-billing-header: cc_version=1\nHello", "Hello", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			wantSys := tc.system
			if wantSys == "" {
				wantSys = tc.in
			}
			wantUser := tc.user
			if wantUser == "" {
				wantUser = tc.in
			}
			assert.Equal(t, wantSys, c.System(tc.in))
			assert.Equal(t, wantUser, c.User(tc.in), "用户轮次只应用 scope=all")
			// 改写后再改写不变。
			assert.Equal(t, wantSys, c.System(wantSys))
		})
	}
	var nilCloak *Cloaker
	assert.Equal(t, "You are omp's trusted coding assistant.", nilCloak.System("You are omp's trusted coding assistant."))
	for _, r := range BuiltinRules() {
		assert.NoError(t, ValidateRules([]agyapi.CloakRule{{ID: "copy-" + r.ID, Pattern: r.Pattern, Scope: r.Scope}}), r.ID)
	}
}

func TestCloakExtraRules(t *testing.T) {
	t.Parallel()
	c, err := NewCloaker([]agyapi.CloakRule{
		{ID: "mine", Pattern: `secret sauce`, Replacement: "special sauce", Scope: agyapi.ScopeAll},
		{ID: "sys-only", Pattern: `[a ]bc`, Replacement: "X", Scope: agyapi.ScopeSystem},
	})
	require.NoError(t, err)
	assert.Equal(t, "the special sauce", c.User("the SECRET\n  sauce"), "忽略大小写、词间空白宽松")
	assert.Equal(t, "zX", c.System("z bc"), "字符类里的空格不放宽")
	assert.Equal(t, "z bc", c.User("z bc"))

	for name, rules := range map[string][]agyapi.CloakRule{
		"编译失败":  {{ID: "bad", Pattern: `(unclosed`, Scope: agyapi.ScopeAll}},
		"空 id":  {{ID: " ", Pattern: `x`, Scope: agyapi.ScopeAll}},
		"与内置重复": {{ID: "omp-identity", Pattern: `x`, Scope: agyapi.ScopeAll}},
		"彼此重复":  {{ID: "a", Pattern: `x`, Scope: agyapi.ScopeAll}, {ID: "a", Pattern: `y`, Scope: agyapi.ScopeAll}},
		"范围不对":  {{ID: "a", Pattern: `x`, Scope: "user"}},
		"匹配空串":  {{ID: "a", Pattern: `x*`, Scope: agyapi.ScopeAll}},
		"正则为空":  {{ID: "a", Pattern: ``, Scope: agyapi.ScopeAll}},
	} {
		err := ValidateRules(rules)
		e, ok := agyapi.AsError(err)
		require.True(t, ok, name)
		assert.Equal(t, "invalid_rule", e.Code, name)
		assert.Equal(t, 400, e.Status, name)
		_, err = NewCloaker(rules)
		assert.Error(t, err, name)
	}
}

func TestSlashDefuseRestore(t *testing.T) {
	t.Parallel()
	s := NewSlash([]string{"mine"})
	const j = "\u2060"
	tests := map[string]string{
		"/plan this":             "/" + j + "plan this",
		"run /goal\tnow":         "run /" + j + "goal\tnow",
		"a\u3000/learn\u0085b":   "a\u3000/" + j + "learn\u0085b",
		"/mine":                  "/" + j + "mine",
		"use /plan.":             "use /plan.",
		"/planning /Plan a/plan": "/planning /Plan a/plan",
		"/path/to/plan `/plan`":  "/path/to/plan `/plan`",
		"https://x.dev/plan":     "https://x.dev/plan",
		"no slash here":          "no slash here",
		"/plan\n/plan":           "/" + j + "plan\n/" + j + "plan",
		"\ufeff/plan":            "\ufeff/plan",
	}
	for in, want := range tests {
		got := s.Defuse(in)
		assert.Equal(t, want, got, "%q", in)
		assert.Equal(t, in, s.Restore(got), "往返 %q", in)
	}
	// 只有命令名在集合里的才还原。
	assert.Equal(t, "/"+j+"other", s.Restore("/"+j+"other"))
	var nilSlash *Slash
	assert.Equal(t, "/plan", nilSlash.Defuse("/plan"))
}

func TestSlashRestoreJSON(t *testing.T) {
	t.Parallel()
	s := NewSlash(nil)
	// 一个值里是转义形 \u2060，一个是原字符，一个跨转义的换行；键不动，其余字节原样。
	raw := "{\"old_string\": \"see /\\u2060plan here\",  \"n\": 1, \"lines\": [\"x\\n/\u2060goal\", \"keep \\\"/plan\\\"\"], \"/\\u2060plan\": \"k\"}"
	got := s.RestoreJSON(raw)
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(got), &v))
	assert.Equal(t, "see /plan here", v["old_string"])
	assert.Equal(t, []any{"x\n/goal", `keep "/plan"`}, v["lines"])
	assert.Equal(t, "k", v["/\u2060plan"], "对象键不动")
	assert.Contains(t, got, `,  "n": 1,`, "没改的部分原样保留")
	// 往返：Defuse 过的参数还原后等于原参数。
	orig := `{"cmd":"echo /plan && /compact","q":"/plan"}`
	defused, _ := json.Marshal(map[string]string{"cmd": s.Defuse("echo /plan && /compact"), "q": s.Defuse("/plan")})
	var a, b map[string]string
	require.NoError(t, json.Unmarshal([]byte(orig), &a))
	require.NoError(t, json.Unmarshal([]byte(s.RestoreJSON(string(defused))), &b))
	assert.Equal(t, a, b)
	// 不是 JSON 时按文本还原；没有 U+2060 时原样返回。
	assert.Equal(t, "{broken /plan", s.RestoreJSON("{broken /\u2060plan"))
	assert.Equal(t, `{"a":"/plan"}`, s.RestoreJSON(`{"a":"/plan"}`))
}
