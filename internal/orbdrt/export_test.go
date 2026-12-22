package orbdrt

import (
	"path/filepath"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// SpaceAgentSpec 给外部测试用：home 下 Space 协调者 omp 的真实启动参数与环境。
func SpaceAgentSpec(home, threadID, prompt string) (args []string, cwd string, env map[string]string, err error) {
	profile := apigen.AgentProfileCoordinator
	r := &Runtime{home: home}
	args, cwd, env, _, err = r.coordinatorAgentSpec(apigen.LinkCtlAgentStartParams{
		ThreadID: threadID, SessionDir: "~/.oryn/threads/" + threadID, Profile: &profile, SystemPrompt: &prompt,
	}, filepath.Join(home, ".oryn", "threads", threadID))
	return args, cwd, env, err
}
