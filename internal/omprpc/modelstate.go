package omprpc

import "encoding/json"

// ModelState 是 get_state 应答 data 里决定会话常驻模型的部分。控制面据此写回线程行，orbd 据此在崩溃自重启时
// 改写 open_session：两处必须按同一套规则取值。
type ModelState struct {
	// PlanMode 为真时 Provider / ModelID / Thinking 是计划模式的临时值，不得当作常驻值。
	PlanMode bool
	// Provider、ModelID 在会话还没有模型时为空。
	Provider, ModelID string
	// Thinking 是思考级别的配置值，没有时为 nil。
	Thinking *string
}

// ParseModelState 解析 get_state 应答的 data；不是 JSON 对象时 ok 为假。
func ParseModelState(state []byte) (m ModelState, ok bool) {
	var st struct {
		Model *struct {
			Provider string `json:"provider"`
			ID       string `json:"id"`
		} `json:"model"`
		ThinkingLevel           *string `json:"thinkingLevel"`
		ThinkingConfigured      *string `json:"thinkingConfigured"`
		ConfiguredThinkingLevel *string `json:"configuredThinkingLevel"`
		PlanModeEnabled         bool    `json:"planModeEnabled"`
	}
	if !isJSONObject(state) || json.Unmarshal(state, &st) != nil {
		return ModelState{}, false
	}
	m.PlanMode = st.PlanModeEnabled
	if st.Model != nil {
		m.Provider, m.ModelID = st.Model.Provider, st.Model.ID
	}
	// Core 19.2.0 起用户选「自动」时 thinkingLevel 是当轮解析出的具体档位（如 high），配置值在
	// configuredThinkingLevel / thinkingConfigured（"auto"）；优先取配置值，避免重启后 open_session 把 auto 覆盖成固定档位。
	m.Thinking = st.ThinkingLevel
	if st.ConfiguredThinkingLevel != nil && *st.ConfiguredThinkingLevel != "" {
		m.Thinking = st.ConfiguredThinkingLevel
	} else if st.ThinkingConfigured != nil && *st.ThinkingConfigured != "" {
		m.Thinking = st.ThinkingConfigured
	}
	return m, true
}
