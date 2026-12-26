package server

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
)

// 助手、主线与 Space 协调者正回答到一半时控制面重启：起来后自动接着答，只接一次；答完之后再重启不再接。
func TestE2ECoordResumeRealOmp(t *testing.T) {
	omp := coretest.PinnedOmp(t, "../..")
	for _, kind := range []string{"助手", "主线", "Space"} {
		t.Run(kind, func(t *testing.T) {
			r := newCoordRig(t, omp, kind)
			asked := func() int {
				r.llm.mu.Lock()
				defer r.llm.mu.Unlock()
				return r.llm.n["main"]
			}
			resumes := func() (n int) {
				for _, text := range r.userTexts(r.id) {
					if strings.HasPrefix(text, "[Oryn auto-resume · automatic]") {
						n++
					}
				}
				return n
			}
			r.restart()
			require.Eventually(t, func() bool {
				r.llm.mu.Lock()
				defer r.llm.mu.Unlock()
				last := r.llm.last["main"]
				has := func(text string) bool {
					return slices.ContainsFunc(last, func(m steerSeen) bool { return strings.Contains(m.text, text) })
				}
				return has("[Oryn auto-resume · automatic]") && has("ASSIGN-main")
			}, 60*time.Second, 20*time.Millisecond, "没有接着答，或看不到原来的任务")
			require.Eventually(t, func() bool { return resumes() == 1 }, 10*time.Second, 50*time.Millisecond)
			close(r.llm.gate("main"))
			r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
			after := asked()
			r.restart()
			time.Sleep(5 * time.Second)
			assert.Equal(t, "idle", r.threadRow(r.id).State)
			assert.Equal(t, after, asked(), "答完的不再接")
			assert.Equal(t, 1, resumes())
		})
	}
}
