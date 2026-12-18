package agentcfg

// AdvisorSettings 是 config.yml 里与 omp 顾问（advisor）相关的设置。
type AdvisorSettings struct {
	// Enabled 是 `advisor.enabled`；没写或不是布尔值为 false（omp 缺省）。
	Enabled bool
	// Model 是顾问用的模型选择器：`modelRoles.advisor`，没配时 `modelRoles.slow`（omp 只在 slow 显式配置时退到它）；
	// 两者都没配为空，此时 Core 从内置候选里自动选择（打开仍会调用模型）。仅供展示。
	Model string
}

// ParseAdvisor 从 config.yml 的内容解析顾问设置。内容为空、YAML 不合法或顶层不是映射时按缺省（关、无模型）。
func ParseAdvisor(config []byte) AdvisorSettings {
	root, err := parseConfigRoot(config)
	if err != nil || root == nil {
		return AdvisorSettings{}
	}
	var out AdvisorSettings
	if n := mapGetDeref(mapGetDeref(root, "advisor"), "enabled"); n != nil && n.ShortTag() == "!!bool" {
		out.Enabled = n.Value == "true"
	}
	roles := mapGetDeref(root, "modelRoles")
	if out.Model = selector(mapGetDeref(roles, "advisor")); out.Model == "" {
		out.Model = selector(mapGetDeref(roles, "slow"))
	}
	return out
}
