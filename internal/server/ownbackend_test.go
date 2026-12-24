package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
)

// 主人自选的记忆后端：项目层优先于全局，两种写法都认；没有配置算没选，读不到或解析不了返回错误。
func TestOwnMemoryBackend(t *testing.T) {
	const project = "prj_01arz3ndektsv4rrffq69g5fav"
	for _, c := range []struct {
		name, global, project, want string
		fail                        bool
	}{
		{name: "没有配置"},
		{name: "全局", global: "memory:\n  backend: hindsight\n", want: "hindsight"},
		{name: "点分写法", global: "memory.backend: hindsight\n", want: "hindsight"},
		{name: "项目层覆盖全局", global: "memory:\n  backend: hindsight\n", project: "memory:\n  backend: mnemopi\n", want: "mnemopi"},
		{name: "项目层没选时用全局", global: "memory:\n  backend: hindsight\n", project: "theme: x\n", want: "hindsight"},
		{name: "只有项目层", project: "memory:\n  backend: hindsight\n", want: "hindsight"},
		{name: "解析不了", global: "memory: [", fail: true},
		{name: "形状不对", global: "memory: hindsight\n", fail: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			s := &Server{}
			var err error
			s.Home, err = agentcfg.NewHome(dir)
			require.NoError(t, err)
			s.ProjectHomes, err = agentcfg.NewProjectHomes(dir)
			require.NoError(t, err)
			ph, err := s.ProjectHomes.For(project)
			require.NoError(t, err)
			for h, body := range map[*agentcfg.Home]string{s.Home: c.global, ph: c.project} {
				if body != "" {
					require.NoError(t, os.MkdirAll(h.Dir(), 0o755))
					require.NoError(t, os.WriteFile(filepath.Join(h.Dir(), agentcfg.ConfigFile), []byte(body), 0o644))
				}
			}
			p := project
			got, err := lazyMemory{s}.OwnBackend(&p)
			assert.Equal(t, c.fail, err != nil, "%v", err)
			assert.Equal(t, c.want, got)
		})
	}
}
