package runnerpath

import "testing"

func TestClean(t *testing.T) {
	cases := []struct {
		goos, in, want string
		ok             bool
	}{
		{"linux", "/a/../b/", "/b", true},
		{"darwin", "/Users/a//code/", "/Users/a/code", true},
		{"windows", `C:\Users\a\code\`, "C:/Users/a/code", true},
		{"windows", "c:/x", "C:/x", true},
		{"windows", `C:\`, "C:/", true},
		{"windows", `C:\..\x`, "C:/x", true},
		{"windows", `\\srv\share\d`, "//srv/share/d", true},
		{"windows", "//srv/share/", "//srv/share", true},
		{"windows", "//srv/share/a/../..", "//srv/share", true},
		{"windows", "//srv", "", false},
		{"windows", "/home/a", "", false},
		{"windows", "C:rel", "", false},
		{"windows", "C:/a\x00b", "", false},
		{"linux", "C:/x", "", false},
		{"linux", "rel/x", "", false},
		{"linux", "/a\x00", "", false},
	}
	for _, c := range cases {
		got, ok := Clean(c.goos, c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("Clean(%q, %q) = %q, %v; want %q, %v", c.goos, c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestWithin(t *testing.T) {
	cases := []struct {
		goos, root, p string
		want          bool
	}{
		{"windows", "C:/Users/A", "C:/users/a/x", true},
		{"windows", "C:/", "C:/x", true},
		{"windows", "C:/a", "C:/ab", false},
		{"linux", "/a", "/ab", false},
		{"linux", "/a", "/a", true},
		{"linux", "/", "/x/y", true},
		{"linux", "/A", "/a/x", false},
	}
	for _, c := range cases {
		if got := Within(c.goos, c.root, c.p); got != c.want {
			t.Errorf("Within(%q, %q, %q) = %v; want %v", c.goos, c.root, c.p, got, c.want)
		}
	}
}

func TestBase(t *testing.T) {
	for in, want := range map[string]string{"C:/": "C:/", "/": "/", "C:/a/proj": "proj", "/home/a": "a", "//srv/share": "share"} {
		if got := Base(in); got != want {
			t.Errorf("Base(%q) = %q; want %q", in, got, want)
		}
	}
}
