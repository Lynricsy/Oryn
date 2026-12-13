package orbdrt

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clientFrame 编码一个带掩码的客户端文本帧（FIN），与 websocket 客户端发出的帧相同。
func clientFrame(payload string) []byte {
	return wsClientFrame(wsHeader{raw: []byte{0x81}, masked: true, mask: [4]byte{0x12, 0x34, 0x56, 0x78}}, []byte(payload))
}

// upstreamMessages 解出前门写给 Chromium 的各帧（去掉掩码后的负载）。
func upstreamMessages(t *testing.T, raw []byte) []string {
	t.Helper()
	r := bytes.NewReader(raw)
	var out []string
	for r.Len() > 0 {
		h, err := readWSHeader(r)
		require.NoError(t, err)
		require.True(t, h.masked, "发往 Chromium 的帧必须带掩码")
		b := make([]byte, h.n)
		_, err = io.ReadFull(r, b)
		require.NoError(t, err)
		maskPayload(b, h.mask)
		out = append(out, string(b))
	}
	return out
}

type pipeRW struct {
	io.Reader
	io.Writer
}

// agent 经前门开的后台标签被改成前台标签；其它命令（包括不带 background 的、大于检查上限的）逐字节原样送达。
func TestCDPFrontDoorForegroundNewTab(t *testing.T) {
	bigURL := "https://example.com/?" + strings.Repeat("a", cdpScanFrame)
	cmds := []string{
		`{"id":1,"method":"Target.createTarget","params":{"url":"about:blank","background":true,"nearTargetId":"T1"}}`,
		`{"id":2,"method":"Target.createTarget","params":{"url":"about:blank"}}`,
		`{"id":3,"method":"Target.createTarget","params":{"url":"about:blank","background":false}}`,
		`{"id":4,"sessionId":"S1","method":"Runtime.evaluate","params":{"expression":"'Target.createTarget'"}}`,
		`{"id":5,"method":"Target.createTarget","params":{"url":"` + bigURL + `","background":true}}`,
	}
	var in bytes.Buffer
	for _, c := range cmds {
		in.Write(clientFrame(c))
	}
	var up bytes.Buffer
	// 已处于 agentUsing：前门转发命令后只刷新时间、不上报（这里不搭上报链路）
	d := &desktop{ctl: deskControl{using: true}}
	err := d.forwardCDPCommands(context.Background(), pipeRW{&in, io.Discard}, &pipeRW{nil, &up}, &sync.Mutex{})
	require.ErrorIs(t, err, io.EOF)

	got := upstreamMessages(t, up.Bytes())
	require.Len(t, got, len(cmds))
	var first struct {
		ID     int                        `json:"id"`
		Method string                     `json:"method"`
		Params map[string]json.RawMessage `json:"params"`
	}
	require.NoError(t, json.Unmarshal([]byte(got[0]), &first), got[0])
	assert.Equal(t, 1, first.ID)
	assert.Equal(t, "Target.createTarget", first.Method)
	assert.NotContains(t, first.Params, "background", "后台标签改成前台")
	assert.JSONEq(t, `"about:blank"`, string(first.Params["url"]))
	assert.JSONEq(t, `"T1"`, string(first.Params["nearTargetId"]), "其余参数保留")
	assert.Equal(t, cmds[1:], got[1:], "其余命令原样送达")
}
