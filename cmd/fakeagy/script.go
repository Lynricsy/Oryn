package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

// Script 是 fakeagy 的脚本（格式见包注释）。
type Script struct {
	Version          string          `json:"version"`
	Models           []ModelOpt      `json:"models"`
	GroupedModels    bool            `json:"groupedModels"`
	Audio            bool            `json:"audio"`
	ThoughtLevels    *[]string       `json:"thoughtLevels"`
	DefaultLevel     string          `json:"defaultLevel"`
	Commands         []string        `json:"commands"`
	RequireLogin     bool            `json:"requireLogin"`
	NewSessionError  *RPCErr         `json:"newSessionError"`
	ResumeError      *RPCErr         `json:"resumeError"`
	ContextSize      int64           `json:"contextSize"`
	DelayMs          int             `json:"delayMs"`
	CloseError       *RPCErr         `json:"closeError"`
	IgnoreCancel     bool            `json:"ignoreCancel"`
	SteerHoldMs      int             `json:"steerHoldMs"`
	Login            LoginScript     `json:"login"`
	Usage            json.RawMessage `json:"usage"`
	UsageUnsupported bool            `json:"usageUnsupported"`
	Turns            []Turn          `json:"turns"`
}

// ModelOpt 是 model 配置项的一个可选值。
type ModelOpt struct {
	Value         string    `json:"value"`
	Name          string    `json:"name"`
	Description   string    `json:"description,omitempty"`
	ThoughtLevels *[]string `json:"thoughtLevels,omitempty"`
	DefaultLevel  string    `json:"defaultLevel,omitempty"`
	ContextSize   int64     `json:"contextSize,omitempty"`
}

// RPCErr 是脚本里写的 JSON-RPC 错误。
type RPCErr struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// LoginScript 控制 `acp --login`。
type LoginScript struct {
	URL        string `json:"url"`
	Email      string `json:"email"`
	RejectCode string `json:"rejectCode"`
}

// Turn 是一个剧本。
type Turn struct {
	Match      string          `json:"match"`
	Times      int             `json:"times"`
	Steps      []Step          `json:"steps"`
	Usage      json.RawMessage `json:"usage"`
	StopReason string          `json:"stopReason"`
}

// Step 是剧本的一步（只写一种键）。
type Step struct {
	Text        string       `json:"text"`
	Thought     string       `json:"thought"`
	Chunk       int          `json:"chunk"`
	Echo        bool         `json:"echo"`
	Tool        *ToolStep    `json:"tool"`
	Tools       []ToolStep   `json:"tools"`
	ListTools   bool         `json:"listTools"`
	Native      *NativeStep  `json:"native"`
	Permission  *PermStep    `json:"permission"`
	UsageUpdate *UsageUpdate `json:"usageUpdate"`
	GenMetadata *GenMetadata `json:"genMetadata"`
	SleepMs     int          `json:"sleepMs"`
	WaitCancel  bool         `json:"waitCancel"`
	Error       *RPCErr      `json:"error"`
	Stop        string       `json:"stop"`
	Exit        *int         `json:"exit"`
}

// ToolStep 是一次 MCP 工具调用。
type ToolStep struct {
	Name           string          `json:"name"`
	Arguments      json.RawMessage `json:"arguments"`
	Server         string          `json:"server"`
	Permission     bool            `json:"permission"`
	ConversationID string          `json:"conversationId"`
	TimeoutMs      int             `json:"timeoutMs"`
}

// NativeStep 模拟一次原生工具运行。
type NativeStep struct {
	Title      string `json:"title"`
	Kind       string `json:"kind"`
	Permission bool   `json:"permission"`
}

// PermStep 单独请求一次权限。
type PermStep struct {
	Title string `json:"title"`
	Kind  string `json:"kind"`
}

// UsageUpdate 是 usage_update 的内容。
type UsageUpdate struct {
	Used int64 `json:"used"`
	Size int64 `json:"size"`
}

// GenMetadata 是会话库 gen_metadata 的一行。
type GenMetadata struct {
	Input      uint64 `json:"input"`
	Output     uint64 `json:"output"`
	CacheRead  uint64 `json:"cacheRead"`
	CacheWrite uint64 `json:"cacheWrite"`
	Thought    uint64 `json:"thought"`
	Raw        string `json:"raw"`
}

const defaultVersion = "1.5.30"

var defaultUsage = json.RawMessage(`{"groups":[{"name":"Gemini","description":"Gemini models","buckets":[` +
	`{"id":"gemini-5h","name":"5 hours","window":"5h","remaining_fraction":0.75,"reset_time":"2026-12-08T00:00:00Z","disabled":false},` +
	`{"id":"gemini-weekly","name":"Weekly","window":"7d","remaining_fraction":0.5,"reset_time":"2026-12-14T00:00:00Z","disabled":false}]}]}`)

func (s *Script) version() string {
	if s.Version != "" {
		return s.Version
	}
	return defaultVersion
}

func (s *Script) models() []ModelOpt {
	if len(s.Models) > 0 {
		return s.Models
	}
	return []ModelOpt{{Value: "gemini-4-carbon", Name: "Gemini 4 Carbon"}, {Value: "gemini-4-hydrogen", Name: "Gemini 4 Hydrogen"}}
}

// 每个模型可单独声明能力；没有覆盖的模型沿用全局脚本。
func (s *Script) modelConfig(id string) (levels []string, level string, size int64) {
	levels, level = s.levels(), s.defaultLevel()
	for _, m := range s.Models {
		if m.Value != id {
			continue
		}
		if m.ThoughtLevels != nil {
			levels, level = *m.ThoughtLevels, ""
			if len(levels) != 0 {
				level = levels[0]
			}
		}
		if m.DefaultLevel != "" {
			level = m.DefaultLevel
		}
		size = m.ContextSize
		break
	}
	return
}

func (s *Script) levels() []string {
	if s.ThoughtLevels != nil {
		return *s.ThoughtLevels
	}
	return []string{"low", "medium", "high"}
}

func (s *Script) defaultLevel() string {
	if s.DefaultLevel != "" {
		return s.DefaultLevel
	}
	lv := s.levels()
	if len(lv) == 0 {
		return ""
	}
	return lv[len(lv)/2]
}

func (s *Script) commands() []string {
	if s.Commands != nil {
		return s.Commands
	}
	return []string{"help", "usage", "model"}
}

func (s *Script) contextSize() int64 {
	if s.ContextSize > 0 {
		return s.ContextSize
	}
	return 512000
}

func (s *Script) usage() json.RawMessage {
	if len(s.Usage) > 0 {
		return s.Usage
	}
	return defaultUsage
}

// turnPicker 按 prompt 文本选剧本，记各剧本用过的次数（全进程共享）。
type turnPicker struct {
	mu   sync.Mutex
	used []int
}

var defaultTurn = Turn{Steps: []Step{{Echo: true}}}

func (p *turnPicker) pick(turns []Turn, text string) Turn {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.used == nil {
		p.used = make([]int, len(turns))
	}
	for i, t := range turns {
		if !strings.Contains(text, t.Match) {
			continue
		}
		if t.Times > 0 && p.used[i] >= t.Times {
			continue
		}
		p.used[i]++
		return t
	}
	return defaultTurn
}

func loadScript(path string) (*Script, error) {
	s := &Script{}
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读脚本：%w", err)
	}
	if err := json.Unmarshal(raw, s); err != nil {
		return nil, fmt.Errorf("解析脚本 %s：%w", path, err)
	}
	return s, nil
}

// options 是命令行。
type options struct {
	login      bool
	geminiDir  string
	logFile    string
	scriptPath string
}

// valueFlags 是带值的开关（真 agy 的与本替身的）。真 agy 顶层子命令（usage、-p）的目录开关写作 --gemini_dir。
var valueFlags = map[string]bool{
	"--gemini-dir": true, "--gemini_dir": true, "--log-file": true, "--script": true, "--ide-mcp-port": true, "--add-dir": true,
	"--agent": true, "--sandbox": true, "--override_user_agent_name": true, "--output-format": true, "-p": true,
	"--print-timeout": true,
}

func parseFlags(args []string) (options, []string) {
	var o options
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasVal := strings.Cut(a, "=")
		if !strings.HasPrefix(a, "-") {
			rest = append(rest, a)
			continue
		}
		if valueFlags[name] && !hasVal && i+1 < len(args) {
			i++
			val = args[i]
		}
		switch name {
		case "--login":
			o.login = true
		case "--gemini-dir", "--gemini_dir":
			o.geminiDir = val
		case "--log-file":
			o.logFile = val
		case "--script":
			o.scriptPath = val
		case "-p":
			rest = append(rest, "-p", val)
		}
	}
	return o, rest
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	o, rest := parseFlags(args)
	if o.scriptPath == "" {
		o.scriptPath = getenv("FAKEAGY_SCRIPT")
	}
	if o.scriptPath == "" {
		// 真 agy 的环境是网关从零构造的（带不进 FAKEAGY_SCRIPT）：端到端测试把脚本放在可执行文件旁边
		if exe, err := os.Executable(); err == nil {
			if _, err := os.Stat(exe + ".json"); err == nil {
				o.scriptPath = exe + ".json"
			}
		}
	}
	for _, a := range args {
		if a == "--version" || a == "version" {
			s, err := loadScript(o.scriptPath)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			fmt.Fprintln(stdout, s.version())
			return 0
		}
	}
	s, err := loadScript(o.scriptPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	switch {
	case len(rest) >= 1 && rest[0] == "acp" && o.login:
		return runLogin(stdin, stdout, stderr, s, o.geminiDir)
	case len(rest) >= 1 && rest[0] == "acp":
		a := newAgent(s, o, stdout, stderr, getenv("FAKEAGY_RECORD"))
		return a.serve(ctx, stdin)
	case len(rest) >= 1 && rest[0] == "usage":
		if s.UsageUnsupported {
			fmt.Fprintln(stderr, `error: unknown command "usage"`)
			return 2
		}
		fmt.Fprintln(stdout, string(s.usage()))
		return 0
	case len(rest) >= 2 && rest[0] == "-p" && rest[1] == "/usage":
		fmt.Fprintf(stdout, `{"command":{"data":%s}}`+"\n", s.usage())
		return 0
	default:
		fmt.Fprintf(stderr, "fakeagy: 不认识的用法 %q\n", args)
		return 2
	}
}
