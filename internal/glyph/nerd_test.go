package glyph

import "testing"

// 与 Core 的 nerd-font-glyphs.test.ts 同一组用例：两边对同一个名字须解析到同一个字形。
func TestNerdByName(t *testing.T) {
	cases := []struct{ name, canonical string }{
		{"nf-md-flask", "nf-md-flask"},
		{"md-flask", "nf-md-flask"},
		{"nf-md-text-box", "nf-md-text_box"},
		{"nf-md-spinner", "nf-fa-spinner"},
		{"nf-mdi-language_rust", "nf-md-language_rust"},
		{"nf-md-text_cursor", "nf-md-cursor_text"},
		{"nf-md-test", "nf-md-test_tube"},
		{"nf-md-timer_sand_half", "nf-md-timer_sand"},
		{"nf-md-go", "nf-dev-go"},
		{"nf-fa-python_logo", "nf-fa-python"},
	}
	for _, c := range cases {
		icon, canonical, ok := NerdByName(c.name)
		if !ok || canonical != c.canonical || !Single(icon, MaxIconBytes) || !IsNerd(icon) {
			t.Errorf("NerdByName(%q) = %q, %q, %v；应为 %q 的 Nerd 字形", c.name, icon, canonical, ok, c.canonical)
		}
	}
	if icon, _, _ := NerdByName("nf-md-flask"); icon != "\U000F0093" {
		t.Errorf("nf-md-flask 的码点 = %U，应为 U+F0093", []rune(icon)[0])
	}
	for _, bad := range []string{"", "nf-", "nf-md-zzqx", "🧪", "nf-md-flask\nmd-x 1", "NF-MD-FLASK "} {
		if _, _, ok := NerdByName(bad); ok {
			t.Errorf("NerdByName(%q) 应认不出", bad)
		}
	}
}
