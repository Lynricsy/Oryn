package threads

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 工作线程与协调对话都登记 thread://；runner 线程不登记（runner 上的 Core 不一定认这条命令）。
func TestInitFramesHostURISchemes(t *testing.T) {
	f := newFixture(t, Config{})
	work := f.thread(f.orb("ready"), StateIdle)
	frames := initFrames(work, nil, true)
	last := frames[len(frames)-1]
	assert.Equal(t, "set_host_uri_schemes", last["type"])
	schemes := last["schemes"].([]apigen.OmpFrame)
	require.Len(t, schemes, 1)
	assert.Equal(t, "thread", schemes[0]["scheme"])

	work.mu.Lock()
	work.cwd = "/w/app"
	work.mu.Unlock()
	assert.NotContains(t, frameTypes(initFrames(work, nil, true)), "set_host_uri_schemes", "runner 线程")
}

// host_uri_request 交给协调服务解析，结果以同 id 的 host_uri_result 写回 agent 流；读以外的操作直接报错；
// host_uri_cancel 之后到达的结果丢弃。
func TestHostURIRequest(t *testing.T) {
	f := newFixture(t, Config{})
	coord := newFakeCoord()
	coord.uris = make(chan ThreadURIRequest, 4)
	coord.uriRes = ThreadURIResult{Content: "thread body"}
	f.s.SetCoordinator(coord)
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)

	result := func() map[string]any {
		t.Helper()
		select {
		case b := <-a.out:
			var m map[string]any
			require.NoError(t, json.Unmarshal(b, &m))
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("没有写回 host_uri_result")
			return nil
		}
	}

	f.s.onFrame(f.ctx, th, orb, []byte(`{"type":"host_uri_request","id":"u1","operation":"read","url":"thread://T-x?tail=2"}`))
	req := <-coord.uris
	assert.Equal(t, ThreadURIRequest{ThreadID: th.id, Kind: KindWork, URL: "thread://T-x?tail=2"}, req)
	assert.Equal(t, map[string]any{"type": "host_uri_result", "id": "u1", "content": "thread body", "contentType": "text/plain"}, result())

	f.s.onFrame(f.ctx, th, orb, []byte(`{"type":"host_uri_request","id":"u2","operation":"write","url":"thread://T-x","content":"x"}`))
	r := result()
	assert.Equal(t, "u2", r["id"])
	assert.Equal(t, true, r["isError"])
	assert.Empty(t, coord.uris, "写操作不交给协调服务")

	// 取消后到达的结果作废
	block := make(chan ThreadURIRequest)
	coord.uris = block
	f.s.onFrame(f.ctx, th, orb, []byte(`{"type":"host_uri_request","id":"u3","operation":"read","url":"thread://"}`))
	f.s.onFrame(f.ctx, th, orb, []byte(`{"type":"host_uri_cancel","id":"c","targetId":"u3"}`))
	<-block
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, sent(a))
}
