package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestRunnerDir(t *testing.T) {
	declared := []apigen.RunnerDir{{Path: "/work/app", Name: "app"}}
	cases := []struct {
		name   string
		runner orbs.Runner
		dir    string
		want   string
		ok     bool
	}{
		{"声明目录之下", orbs.Runner{Row: db.Runner{Os: "linux"}, Dirs: declared}, "/work/app/sub/../x/", "/work/app/x", true},
		{"声明目录之外", orbs.Runner{Row: db.Runner{Os: "linux"}, Dirs: declared}, "/elsewhere/x", "/elsewhere/x", false},
		{"前缀相同的兄弟目录", orbs.Runner{Row: db.Runner{Os: "linux"}, Dirs: declared}, "/work/apple", "/work/apple", false},
		{"any-dir 任意绝对路径", orbs.Runner{Row: db.Runner{Os: "linux"}, Features: []string{orbs.FeatureAnyDir}}, "/elsewhere/x", "/elsewhere/x", true},
		{"any-dir 仍要绝对路径", orbs.Runner{Row: db.Runner{Os: "linux"}, Features: []string{orbs.FeatureAnyDir}}, "rel/x", "", false},
		{"windows any-dir", orbs.Runner{Row: db.Runner{Os: "windows"}, Features: []string{orbs.FeatureAnyDir}}, `D:\proj`, "D:/proj", true},
		{"windows 声明目录不分大小写", orbs.Runner{Row: db.Runner{Os: "windows"}, Dirs: []apigen.RunnerDir{{Path: "C:/Users/A/code"}}}, `c:\users\a\code\x`, "C:/users/a/code/x", true},
		{"windows 不认 POSIX 路径", orbs.Runner{Row: db.Runner{Os: "windows"}, Features: []string{orbs.FeatureAnyDir}}, "/home/a", "", false},
	}
	for _, c := range cases {
		got, ok := runnerDir(c.runner, c.dir)
		assert.Equal(t, c.want, got, c.name)
		assert.Equal(t, c.ok, ok, c.name)
	}
}
