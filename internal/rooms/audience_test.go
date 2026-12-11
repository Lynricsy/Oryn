package rooms

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

var testMembers = []Member{
	{BotID: "b_mc_news", Name: "Minecraft 资讯"},
	{BotID: "b_mc_arch", Name: "Minecraft 归档"},
	{BotID: "b_xm", Name: "小明"},
	{BotID: "b_rs", Name: "Research Bot"},
	{BotID: "b_alice", Name: "Alice"},
}

func TestAliases(t *testing.T) {
	got := Aliases(testMembers)
	want := map[string]string{
		"minecraft 资讯": "b_mc_news", "minecraft资讯": "b_mc_news", "资讯": "b_mc_news",
		"minecraft 归档": "b_mc_arch", "minecraft归档": "b_mc_arch", "归档": "b_mc_arch",
		"小明":           "b_xm",
		"research bot": "b_rs", "researchbot": "b_rs", "research": "b_rs",
		"alice": "b_alice",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("Aliases = %v\n应为 %v", got, want)
	}

	// 全名优先于别人的词；两个成员全名相同时谁也不指
	got = Aliases([]Member{{"b1", "Nova"}, {"b2", "Nova Lab"}, {"b3", "Echo"}, {"b4", "echo"}})
	if got["nova"] != "b1" || got["lab"] != "b2" || got["nova lab"] != "b2" {
		t.Fatalf("全名优先：%v", got)
	}
	if _, ok := got["echo"]; ok {
		t.Fatalf("同名成员不应有别名：%v", got)
	}
}

func TestParse(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		author  string
		owner   bool
		replyTo string
		kind    AudienceKind
		named   string // 逗号分隔
	}{
		{"open", "大家怎么看这个方案？", "", true, "", AudienceOpen, ""},
		{"@所有人", "@所有人 开会了", "", true, "", AudienceEveryone, ""},
		{"@everyone 大写", "ping @Everyone", "", true, "", AudienceEveryone, ""},
		{"@all", "@all: status?", "", true, "", AudienceEveryone, ""},
		{"@allen 不是 all", "@allen 你好", "", true, "", AudienceOpen, ""},
		{"@全体加点名仍是全体", "@小明 @all 看下", "", true, "", AudienceEveryone, ""},
		{"英文名大小写", "@ALICE can you check?", "", true, "", AudienceNamed, "b_alice"},
		{"英文名后接中文", "@Alice你看看", "", true, "", AudienceNamed, "b_alice"},
		{"英文名须词边界", "@Alicette hi", "", true, "", AudienceOpen, ""},
		{"中文名后紧跟文字", "请@小明帮忙整理一下", "", true, "", AudienceNamed, "b_xm"},
		{"共享首词不指向任何人", "@Minecraft 帮我看看", "", true, "", AudienceOpen, ""},
		{"全名最长匹配", "@Minecraft 归档 请存档", "", true, "", AudienceNamed, "b_mc_arch"},
		{"去空格全名", "@minecraft资讯 有新闻吗", "", true, "", AudienceNamed, "b_mc_news"},
		{"独占词", "@资讯 @归档 你们俩", "", true, "", AudienceNamed, "b_mc_news,b_mc_arch"},
		{"通用词不是别名", "@bot 在吗", "", true, "", AudienceOpen, ""},
		{"独占的非通用词", "@research 查一下", "", true, "", AudienceNamed, "b_rs"},
		{"按成员顺序去重", "@Alice @小明 @alice", "", true, "", AudienceNamed, "b_xm,b_alice"},
		{"邮箱不是点名", "发到 a@alice.com", "", true, "", AudienceOpen, ""},
		{"路径不是点名", "看 /path/@alice 这个文件", "", true, "", AudienceOpen, ""},
		{"回复即点名", "好的", "", true, "b_xm", AudienceNamed, "b_xm"},
		{"回复加 @", "@Alice 也看看", "", true, "b_xm", AudienceNamed, "b_xm,b_alice"},
		{"回复非成员忽略", "好的", "", true, "b_gone", AudienceOpen, ""},
		{"作者自排除", "@小明 @Alice 我来", "b_xm", false, "", AudienceNamed, "b_alice"},
		{"只点自己是 open", "@小明 记一下", "b_xm", false, "", AudienceOpen, ""},
		{"回复自己是 open", "补充一句", "b_xm", false, "b_xm", AudienceOpen, ""},
		{"Bot 的 everyone", "@everyone 我做完了", "b_xm", false, "", AudienceEveryone, ""},
		{"主人行不认裸名", "小明 你来做", "", true, "", AudienceOpen, ""},
		{"Bot 行认裸全名", "这部分交给小明比较好", "b_alice", false, "", AudienceNamed, "b_xm"},
		{"Bot 行裸英文全名", "I think Alice should review.", "b_xm", false, "", AudienceNamed, "b_alice"},
		{"Bot 行裸名须词边界", "Alicette said hi", "b_xm", false, "", AudienceOpen, ""},
		{"Bot 行裸名不认独占词", "资讯 已更新", "b_alice", false, "", AudienceOpen, ""},
		{"Bot 行裸全名带空格", "Minecraft 归档 会处理", "b_alice", false, "", AudienceNamed, "b_mc_arch"},
		{"Bot 行裸名在邮箱里", "mail alice@example.com", "b_xm", false, "", AudienceOpen, ""},
		{"Bot 行裸名在路径里", "see /home/小明/notes.md", "b_alice", false, "", AudienceOpen, ""},
		{"Bot 行裸名在 URL 里", "https://example.com?u=alice", "b_xm", false, "", AudienceOpen, ""},
		{"Bot 行裸名是域名", "open alice.dev", "b_xm", false, "", AudienceOpen, ""},
		{"Bot 行裸名后接句号", "Ask Alice.", "b_xm", false, "", AudienceNamed, "b_alice"},
		{"Bot 行裸名是作者自己", "小明在此", "b_xm", false, "", AudienceOpen, ""},
		{"行内代码里的 @all", "跑一下 `notify @all` 的脚本", "", true, "", AudienceOpen, ""},
		{"双反引号代码里有单反引号", "``a ` @all``", "", true, "", AudienceOpen, ""},
		{"代码外的点名照常", "`x := 1` @Alice 看看", "", true, "", AudienceNamed, "b_alice"},
		{"未闭合的反引号按普通字符", "`@Alice 看看", "", true, "", AudienceNamed, "b_alice"},
		{"行内代码不跨空行", "`a\n\n@Alice 看看 `", "", true, "", AudienceNamed, "b_alice"},
		{"围栏代码里的点名", "看这段\n```go\n// @Alice @all\n```\n怎么样", "", true, "", AudienceOpen, ""},
		{"围栏之后的点名照常", "~~~\n@all\n~~~\n@小明 看下", "", true, "", AudienceNamed, "b_xm"},
		{"未闭合的围栏到末尾", "```\n@Alice\n", "", true, "", AudienceOpen, ""},
		{"短围栏关不上长围栏", "````\n```\n@Alice\n```\n````\n@小明", "", true, "", AudienceNamed, "b_xm"},
		{"引用里的围栏", "> ```\n> @Alice\n> ```\n@小明", "", true, "", AudienceNamed, "b_xm"},
		{"引用结束围栏随之结束", "> ```\n> @Alice\n@小明 看下", "", true, "", AudienceNamed, "b_xm"},
		{"Bot 行代码里的裸名", "改成 `alice := load()` 就行", "b_xm", false, "", AudienceOpen, ""},
		{"Bot 行围栏里的裸全名", "```\n小明.run()\n```", "b_alice", false, "", AudienceOpen, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Parse(tc.text, tc.author, tc.owner, tc.replyTo, testMembers)
			if got.Kind != tc.kind || strings.Join(got.Named, ",") != tc.named {
				t.Fatalf("Parse(%q) = %+v，应为 %s [%s]", tc.text, got, tc.kind, tc.named)
			}
			if got.Kind != AudienceNamed && got.Named != nil {
				t.Fatalf("非 named 时 Named 应为空：%v", got.Named)
			}
		})
	}
}

func TestParseOneCharName(t *testing.T) {
	ms := []Member{{"b1", "K"}, {"b2", "Lumen"}}
	// 单字全名能被 @，但不认裸名
	if got := Parse("@k 看看", "", true, "", ms); !slices.Equal(got.Named, []string{"b1"}) {
		t.Fatalf("@k = %+v", got)
	}
	if got := Parse("k should look", "b2", false, "", ms); got.Kind != AudienceOpen {
		t.Fatalf("单字裸名 = %+v", got)
	}
}
