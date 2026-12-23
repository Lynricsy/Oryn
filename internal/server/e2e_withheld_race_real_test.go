package server

import (
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 插话还在 agent 的排队区里时打码，用钉住的真实 omp、按模型实际收到的像素判定。没有 omp 时跳过（CI 没有）。

func (r *steerRig) redImage(ref string) map[string]any {
	return map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch("red")), "orynRef": ref}
}

// 打码与模型读取同时发生：要么模型先读到（原图、没有说明），要么撤回（没有图、有说明）；消息不多不少一条。
func TestE2EWithheldRecallRacesReadRealOmp(t *testing.T) {
	r := newSteerRig(t, "main")
	gate := "main"
	read, recalled := 0, 0
	for i := range 30 {
		att := r.upload("red.png", r.id, swatch("red")).ID
		look, pause := fmt.Sprintf("look%d.", i), fmt.Sprintf("PAUSE%d", i)
		got := r.cmd(map[string]any{"type": "steer", "message": look, "images": []any{r.redImage(att)}})
		require.Equal(t, true, got["success"], "%v", got)
		got = r.cmd(map[string]any{"type": "steer", "message": pause})
		require.Equal(t, true, got["success"], "%v", got)
		done := make(chan struct{})
		go func() {
			time.Sleep(time.Duration(rand.IntN(12000)) * time.Microsecond)
			close(r.llm.gate(gate))
			close(done)
		}()
		time.Sleep(time.Duration(rand.IntN(6000)) * time.Microsecond)
		r.withhold(r.id, []string{att}, []string{fmt.Sprintf("m%d", i)})
		<-done
		// 撤回后重发的那条可能排在 PAUSE 后面：再停一次，等它也读到
		time.Sleep(300 * time.Millisecond)
		next := pause + "0000"
		got = r.cmd(map[string]any{"type": "steer", "message": next})
		require.Equal(t, true, got["success"], "%v", got)
		close(r.llm.gate("main/" + pause))
		pause = next
		gate = "main/" + pause
		var seen []steerSeen
		require.Eventually(t, func() bool {
			r.llm.mu.Lock()
			defer r.llm.mu.Unlock()
			seen = nil
			paused := false
			for _, m := range r.llm.last["main"] {
				paused = paused || strings.Contains(m.text, pause)
				if strings.Contains(m.text, look) {
					seen = append(seen, m)
				}
			}
			return paused && len(seen) > 0
		}, 60*time.Second, 5*time.Millisecond, "第 %d 轮没有读到", i)
		if len(seen) != 1 {
			t.Fatalf("第 %d 轮收到 %d 条：%v", i, len(seen), seen)
		}
		noted := strings.Contains(seen[0].text, "[Oryn: ")
		assert.Equal(t, !noted, len(seen[0].images) == 1, "第 %d 轮说明与实际不符：%v", i, seen[0])
		if noted {
			recalled++
		} else {
			read++
		}
	}
	t.Logf("模型先读到 %d 次，撤回 %d 次", read, recalled)
	close(r.llm.gate(gate))
}

// 打码之后控制面立刻重启（撤回可能进行到任何一步）：原图不送达，正文不丢。
func TestE2EWithheldRecallThenRestartRealOmp(t *testing.T) {
	for _, delay := range []time.Duration{0, time.Millisecond, 3 * time.Millisecond, 6 * time.Millisecond, 10 * time.Millisecond, 20 * time.Millisecond, 50 * time.Millisecond} {
		t.Run(delay.String(), func(t *testing.T) {
			r := newSteerRig(t, "main")
			got := r.cmd(map[string]any{"type": "steer", "message": "look.", "images": []any{r.redImage(r.att["red"]), map[string]any{"type": "image", "mimeType": "image/png",
				"data": base64.StdEncoding.EncodeToString(swatch("green")), "orynRef": r.att["green"]}}, "orynAttachments": []string{r.att["red"], r.att["green"]}})
			require.Equal(t, true, got["success"], "%v", got)
			r.withhold(r.id, []string{r.att["red"]}, []string{"m1"})
			time.Sleep(delay)
			r.restart()
			got = r.cmd(map[string]any{"type": "steer", "message": "THE-END"})
			require.Equal(t, true, got["success"], "%v", got)
			time.Sleep(time.Second)
			seen := r.read("main", "look.", "THE-END")
			assert.Len(t, seen, 1, "%v", seen)
			assert.Equal(t, []string{"green"}, colours(seen))
		})
	}
}
