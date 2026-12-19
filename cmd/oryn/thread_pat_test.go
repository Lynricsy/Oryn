package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// patServer 是访问令牌模式的假控制面：校验 Bearer oat_test，记录每个请求，按 "方法 路径" 分派。
type patServer struct {
	mu     sync.Mutex
	reqs   []recordedReq
	routes map[string]func(w http.ResponseWriter, r *http.Request, body []byte)
	srv    *httptest.Server
}

func newPATServer(t *testing.T) *patServer {
	s := &patServer{routes: map[string]func(http.ResponseWriter, *http.Request, []byte){}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		assert.Equal(t, "Bearer oat_test", r.Header.Get("Authorization"))
		s.mu.Lock()
		s.reqs = append(s.reqs, recordedReq{r.Method, r.URL.Path, r.URL.RawQuery, b})
		h := s.routes[r.Method+" "+r.URL.Path]
		s.mu.Unlock()
		if h == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"code": "not_found", "message": "no route"})
			return
		}
		h(w, r, b)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *patServer) handle(route string, h func(w http.ResponseWriter, r *http.Request, body []byte)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[route] = h
}

func (s *patServer) json(route string, status int, v any) {
	s.handle(route, func(w http.ResponseWriter, _ *http.Request, _ []byte) { writeJSON(w, status, v) })
}

func (s *patServer) requests() []recordedReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedReq(nil), s.reqs...)
}

// paths 是收到的请求的 "方法 路径" 列表。
func (s *patServer) paths() []string {
	var out []string
	for _, r := range s.requests() {
		out = append(out, r.Method+" "+r.Path)
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// usePAT 让 CLI 以访问令牌连 base：ORYN_API_URL + ORYN_API_TOKEN，credentials.json 指向不存在的文件。
func usePAT(t *testing.T, base string) {
	t.Setenv("ORYN_API_URL", base)
	t.Setenv("ORYN_API_TOKEN", "oat_test")
	t.Setenv("ORYN_CREDENTIALS", filepath.Join(t.TempDir(), "credentials.json"))
	t.Setenv("ORYN_THREAD_ID", "")
}

// runOryn 经根命令跑一次 `oryn <args>`，返回 stdout、stderr 与错误；跑完把所用命令的标志复位。
func runOryn(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	c, err := root.ExecuteContextC(context.Background())
	root.SetOut(nil)
	root.SetErr(nil)
	root.SetArgs(nil)
	if c != nil {
		resetFlags(c)
	}
	return out.String(), errb.String(), err
}

func resetFlags(c *cobra.Command) {
	c.Flags().VisitAll(func(f *pflag.Flag) {
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			_ = sv.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	})
}

func requireUsageExit(t *testing.T, err error) {
	t.Helper()
	var ec *exitCodeError
	require.ErrorAs(t, err, &ec)
	assert.Equal(t, 2, ec.code)
}

func sampleExternalThread(id string) apigen.ExternalThread {
	return apigen.ExternalThread{
		ID: id, URL: "https://oryn.test/t/" + id, Title: "修 bug", Labels: []string{"ci"},
		State: apigen.ThreadStateIdle, Status: apigen.ExternalThreadCompleted, Settled: true,
		CreatedAt: 1_700_000_000_000, UpdatedAt: 1_700_000_000_000,
	}
}

// M38 S8：访问令牌下 `thread new` 只打 `POST /external/threads`，--project 原样作 project（不调 /projects），
// stdout 是线程 id，网页地址在 stderr；--json 输出 ExternalThread。
func TestAccessTokenThreadNew(t *testing.T) {
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	var got apigen.ExternalCreateThreadRequest
	var raw map[string]any
	s.handle("POST /api/v1/external/threads", func(w http.ResponseWriter, _ *http.Request, body []byte) {
		got, raw = apigen.ExternalCreateThreadRequest{}, nil
		require.NoError(t, json.Unmarshal(body, &got))
		require.NoError(t, json.Unmarshal(body, &raw))
		writeJSON(w, http.StatusCreated, sampleExternalThread("T-1"))
	})

	out, errOut, err := runOryn(t, "thread", "new", "--project", "demo", "--title", "修 bug", "--label", "ci", "--label", "api", "修一下 CI")
	require.NoError(t, err)
	assert.Equal(t, "T-1\n", out)
	assert.Contains(t, errOut, "https://oryn.test/t/T-1")
	assert.Equal(t, "修一下 CI", got.Message)
	assert.Equal(t, "demo", *got.Project)
	assert.Equal(t, "修 bug", *got.Title)
	assert.Equal(t, []string{"ci", "api"}, got.Labels)
	assert.NotContains(t, raw, "model")

	out, _, err = runOryn(t, "thread", "new", "--json", "只给消息")
	require.NoError(t, err)
	var th apigen.ExternalThread
	require.NoError(t, json.Unmarshal([]byte(out), &th))
	assert.Equal(t, apigen.ExternalThreadCompleted, th.Status)
	assert.Equal(t, "只给消息", got.Message)
	assert.Nil(t, got.Project)
	assert.Nil(t, got.Title)
	assert.NotContains(t, raw, "labels")

	assert.Equal(t, []string{"POST /api/v1/external/threads", "POST /api/v1/external/threads"}, s.paths())
}

// 服务端的 Error{code, message} 按 apiError 的现有格式带出（不是用法错误）。
func TestAccessTokenThreadNewServerError(t *testing.T) {
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	s.json("POST /api/v1/external/threads", http.StatusForbidden, map[string]string{"code": "project_not_allowed", "message": "该令牌不能在这个项目里建线程"})
	_, _, err := runOryn(t, "thread", "new", "--project", "other", "hi")
	require.EqualError(t, err, "该令牌不能在这个项目里建线程 (403 project_not_allowed)")
	var ec *exitCodeError
	assert.False(t, errors.As(err, &ec))
}

// 访问令牌下 `thread new` 只接受 --project / --title / --label / --json：其余参数退出码 2，不发请求。
func TestAccessTokenThreadNewRejectsFlags(t *testing.T) {
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	for _, tc := range []struct {
		bad  string
		args []string
	}{
		{"不支持 --no-project", []string{"--no-project"}},
		{"不支持 --provider", []string{"--provider", "p"}},
		{"不支持 --type", []string{"--type", "large"}},
		{"不支持 --orb", []string{"--orb", "orb-1"}},
		{"不支持 --browser-profile", []string{"--browser-profile", "work"}},
		{"不支持 --readonly", []string{"--readonly"}},
		{"不支持 --takeover", []string{"--takeover"}},
		{"不支持 --space", []string{"--space", "s"}},
		{"不支持 --dir --runner", []string{"--runner", "r", "--dir", "/srv"}},
		{"不支持 --worktree", []string{"--worktree", "w"}},
		{"不支持 --share-dir", []string{"--share-dir"}},
		{"不支持 --app --box", []string{"--box", "b", "--app", "a"}},
		{"不支持 --space）", []string{"--project", "demo", "--space", "s"}},
	} {
		_, _, err := runOryn(t, append(append([]string{"thread", "new"}, tc.args...), "hi")...)
		requireUsageExit(t, err)
		assert.Contains(t, err.Error(), tc.bad, tc.args)
	}
	assert.Empty(t, s.requests())
}

// 访问令牌下 `thread show` 读 `GET /external/threads/{id}`：打印 status / settled 与最后一条回复；--json 原样输出。
func TestAccessTokenThreadShow(t *testing.T) {
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	th := sampleExternalThread("T-1")
	th.Status, th.Settled, th.State = apigen.ExternalThreadWaitingForOwner, true, apigen.ThreadStateAwaitingInput
	th.LastAssistantText = new("要用哪个分支？\n")
	s.json("GET /api/v1/external/threads/T-1", http.StatusOK, th)

	out, _, err := runOryn(t, "thread", "show", "T-1")
	require.NoError(t, err)
	assert.Contains(t, out, "Status   waiting_for_owner\n")
	assert.Contains(t, out, "Settled  true\n")
	assert.Contains(t, out, "State    awaiting_input\n")
	assert.Contains(t, out, "Labels   ci\n")
	assert.Contains(t, out, "URL      https://oryn.test/t/T-1\n")
	assert.Contains(t, out, "\n\n要用哪个分支？\n")

	out, _, err = runOryn(t, "thread", "show", "--json", "T-1")
	require.NoError(t, err)
	var back apigen.ExternalThread
	require.NoError(t, json.Unmarshal([]byte(out), &back))
	assert.Equal(t, th, back)

	assert.Equal(t, []string{"GET /api/v1/external/threads/T-1", "GET /api/v1/external/threads/T-1"}, s.paths())
}

// --entries 改读 `/messages`，跟随 nextCursor 直到 hasMore 为假，逐条打印 `[role] text`（控制字符换成空格）。
func TestAccessTokenThreadShowEntriesPaginates(t *testing.T) {
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	s.handle("GET /api/v1/external/threads/T-1/messages", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch r.URL.Query().Get("cursor") {
		case "":
			writeJSON(w, http.StatusOK, apigen.ExternalMessagePage{
				Messages:   []apigen.ExternalMessage{{ID: "e1", Role: apigen.ExternalMessageUser, Text: "修 CI"}},
				NextCursor: new("c1"), HasMore: true,
			})
		case "c1":
			writeJSON(w, http.StatusOK, apigen.ExternalMessagePage{
				Messages:   []apigen.ExternalMessage{{ID: "e2", Role: apigen.ExternalMessageAssistant, Text: "好的\n已修\x1b[31m"}},
				NextCursor: new("c2"), HasMore: false,
			})
		default:
			t.Errorf("unexpected cursor %q", r.URL.RawQuery)
		}
	})

	out, _, err := runOryn(t, "thread", "show", "--entries", "T-1")
	require.NoError(t, err)
	assert.Equal(t, "[user] 修 CI\n[assistant] 好的\n已修 [31m\n", out)
	reqs := s.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, "/api/v1/external/threads/T-1/messages", reqs[0].Path)
	assert.Equal(t, "limit=200", reqs[0].RawQuery)
	assert.Equal(t, "cursor=c1&limit=200", reqs[1].RawQuery)
}

// 服务端给了 hasMore 却没有新游标时报错，而不是死循环。
func TestAccessTokenThreadShowEntriesStuckCursor(t *testing.T) {
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	s.json("GET /api/v1/external/threads/T-1/messages", http.StatusOK, apigen.ExternalMessagePage{Messages: []apigen.ExternalMessage{}, HasMore: true})
	_, _, err := runOryn(t, "thread", "show", "--entries", "T-1")
	require.Error(t, err)
	assert.Len(t, s.requests(), 1)
}

// 访问令牌下 `thread send` 打 `POST /external/threads/{id}/messages`，缺省 steer、--queue 映射为 steer: false；不换 WS 票据。
func TestAccessTokenThreadSend(t *testing.T) {
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	var bodies []map[string]any
	s.handle("POST /api/v1/external/threads/T-1/messages", func(w http.ResponseWriter, _ *http.Request, body []byte) {
		var m map[string]any
		require.NoError(t, json.Unmarshal(body, &m))
		bodies = append(bodies, m)
		writeJSON(w, http.StatusAccepted, apigen.ExternalMessageAccepted{ThreadID: "T-1", Queued: true})
	})

	_, errOut, err := runOryn(t, "thread", "send", "T-1", "继续")
	require.NoError(t, err)
	assert.Equal(t, "已发送\n", errOut)
	_, _, err = runOryn(t, "thread", "send", "--queue", "T-1", "做完再看")
	require.NoError(t, err)

	require.Len(t, bodies, 2)
	assert.Equal(t, map[string]any{"message": "继续", "steer": true}, bodies[0])
	assert.Equal(t, map[string]any{"message": "做完再看", "steer": false}, bodies[1])
	assert.Equal(t, []string{"POST /api/v1/external/threads/T-1/messages", "POST /api/v1/external/threads/T-1/messages"}, s.paths())
}

// `thread send --timeout` 只对 WS 等应答有意义：访问令牌下退出码 2，不发请求。
func TestAccessTokenThreadSendRejectsFlags(t *testing.T) {
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	_, _, err := runOryn(t, "thread", "send", "--timeout", "1m", "T-1", "hi")
	requireUsageExit(t, err)
	assert.Contains(t, err.Error(), "--timeout")
	assert.Empty(t, s.requests())
}

// 其余命令在访问令牌下统一报错（退出码 2），不发请求。
func TestAccessTokenRejectsOtherCommands(t *testing.T) {
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	for _, args := range [][]string{
		{"thread", "list"},
		{"thread", "archive", "T-1"},
		{"thread", "wait", "T-1"},
		{"thread", "rpc", "T-1", `{"type":"get_state"}`},
		{"thread", "abort", "T-1"},
		{"thread", "fork", "T-1"},
		{"project", "ls"},
		{"stats"},
		{"clone", "demo", t.TempDir()},
		{"git-identity", "get"},
		{"git-credential", "get"},
		{"provider", "ls"},
	} {
		_, _, err := runOryn(t, args...)
		requireUsageExit(t, err)
		assert.EqualError(t, err, errAccessTokenOnly, args)
	}
	assert.Empty(t, s.requests())
}

// 不用 CLI 凭据的本地命令放行：login、provider run、help、shell 补全。
func TestAccessTokenAllowsLocalCommands(t *testing.T) {
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	require.True(t, accessTokenMode())
	for _, c := range []*cobra.Command{loginCmd, providerRunCmd, threadNewCmd, threadShowCmd, threadSendCmd} {
		assert.NoError(t, accessTokenGate(c, nil), c.CommandPath())
	}
	out, _, err := runOryn(t, "help", "thread")
	require.NoError(t, err)
	assert.Contains(t, out, "thread")
	// cobra 在首次 Execute 时就定下了 completion 的输出目标，这里只看它放行且不报错
	_, _, err = runOryn(t, "completion", "bash")
	require.NoError(t, err)
	assert.Empty(t, s.requests())
}

// accessTokenMode 沿用 loadCredentials：ORYN_API_URL + ORYN_API_TOKEN 优先于 credentials.json；orb 内（经 orbd.sock）不算。
func TestAccessTokenModeSources(t *testing.T) {
	t.Setenv("ORYN_ORB", "")
	file := filepath.Join(t.TempDir(), "credentials.json")
	t.Setenv("ORYN_CREDENTIALS", file)
	t.Setenv("ORYN_API_URL", "")
	t.Setenv("ORYN_API_TOKEN", "")
	assert.False(t, accessTokenMode(), "未登录")

	require.NoError(t, os.WriteFile(file, []byte(`{"url":"https://oryn.test","token":"oat_file"}`), 0o600))
	assert.True(t, accessTokenMode(), "credentials.json 里的访问令牌")

	t.Setenv("ORYN_API_URL", "https://oryn.test")
	t.Setenv("ORYN_API_TOKEN", "odt_env")
	assert.False(t, accessTokenMode(), "环境变量优先")

	t.Setenv("ORYN_API_TOKEN", "")
	t.Setenv("ORYN_ORB", "1")
	assert.False(t, accessTokenMode(), "orb 内走 orbd.sock")
}

// orb 内把访问令牌设进 ORYN_API_TOKEN 时 inOrb() 为假：thread show / send / new 走 REST 对外接口，不碰 orbd.sock。
func TestAccessTokenInOrbUsesREST(t *testing.T) {
	orbd := startFakeOrbd(t, func(context.Context, string, json.RawMessage, *orbsock.Responder) (any, error) {
		return nil, errors.New("orbd must not be called")
	})
	s := newPATServer(t)
	usePAT(t, s.srv.URL)
	require.Equal(t, "1", os.Getenv("ORYN_ORB"))
	s.json("POST /api/v1/external/threads", http.StatusCreated, sampleExternalThread("T-2"))
	s.json("GET /api/v1/external/threads/T-2", http.StatusOK, sampleExternalThread("T-2"))
	s.json("POST /api/v1/external/threads/T-2/messages", http.StatusAccepted, apigen.ExternalMessageAccepted{ThreadID: "T-2", Queued: true})

	_, _, err := runOryn(t, "thread", "new", "hi")
	require.NoError(t, err)
	_, _, err = runOryn(t, "thread", "show", "T-2")
	require.NoError(t, err)
	_, _, err = runOryn(t, "thread", "send", "T-2", "more")
	require.NoError(t, err)
	_, _, err = runOryn(t, "thread", "list")
	requireUsageExit(t, err)

	assert.Equal(t, []string{
		"POST /api/v1/external/threads",
		"GET /api/v1/external/threads/T-2",
		"POST /api/v1/external/threads/T-2/messages",
	}, s.paths())
	orbd.mu.Lock()
	defer orbd.mu.Unlock()
	assert.Empty(t, orbd.reqs)
}

// 设备令牌（odt_）的行为不变：thread show 读 `/api/v1/threads/{id}`，thread list 不被拦。
func TestDeviceTokenThreadCommandsUnchanged(t *testing.T) {
	f := newFakeAPI(t)
	t.Setenv("ORYN_ORB", "")
	t.Setenv("ORYN_API_URL", f.srv.URL)
	t.Setenv("ORYN_API_TOKEN", "odt_test")
	t.Setenv("ORYN_CREDENTIALS", filepath.Join(t.TempDir(), "credentials.json"))
	f.json("GET /api/v1/threads/T-1", http.StatusOK, sampleThread("T-1"))
	f.json("GET /api/v1/threads", http.StatusOK, apigen.ThreadList{Threads: []apigen.Thread{sampleThread("T-1")}})
	f.json("GET /api/v1/projects", http.StatusOK, apigen.ProjectList{Projects: []apigen.Project{}})

	require.False(t, accessTokenMode())
	_, _, err := runOryn(t, "thread", "show", "T-1")
	require.NoError(t, err)
	_, _, err = runOryn(t, "thread", "list")
	require.NoError(t, err)
	_, _, err = runOryn(t, "thread", "new", "--project", "demo", "--type", "large", "hi")
	require.EqualError(t, err, `项目 "demo" 不存在`)

	var paths []string
	for _, r := range f.requests() {
		paths = append(paths, r.Method+" "+r.Path)
	}
	assert.Equal(t, []string{"GET /api/v1/threads/T-1", "GET /api/v1/threads", "GET /api/v1/projects"}, paths)
}
