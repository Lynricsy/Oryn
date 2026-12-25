package orbdrt

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 真跑 oryn-orb.ts 的 oryn_stop_turn（testdata/stop_turn.ts）：回合标识不一致时不中止。
func TestStopTurnTool(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跳过扩展实跑检查")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bun, "testdata/stop_turn.ts", "assets/oryn-orb.ts").CombinedOutput()
	require.NoError(t, err, "stop_turn.ts 失败：\n%s", string(out))
	assert.Equal(t, "OK", strings.TrimSpace(string(out)))
}

// 真跑 oryn-orb.ts 对提问结果的改写（testdata/ask_declined.ts）：主人没有回答时，agent 不会把预选项当成主人选的。
func TestAskDeclinedResult(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跳过扩展实跑检查")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bun, "testdata/ask_declined.ts", "assets/oryn-orb.ts").CombinedOutput()
	require.NoError(t, err, "ask_declined.ts 失败：\n%s", string(out))
	assert.Equal(t, "OK", strings.TrimSpace(string(out)))
}
