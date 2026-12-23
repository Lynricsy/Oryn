package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 登记打码与模型读取的每一种先后（真实 omp，图大到会被缩放、转码）：模型实际收到的像素、登记接口的答复、最终给主人看的结果三者一致，
// 文字与无关的图只送达一次。没有钉住的 omp 时跳过（CI 没有）。ORYN_REDACT_ROUNDS 是每一种先后跑几遍。
func TestE2EWithheldTimingRealOmp(t *testing.T) {
	omp := coretest.PinnedOmp(t, "../..")
	if _, err := exec.LookPath("magick"); err != nil {
		t.Skip("需要 ImageMagick 解开 WebP")
	}
	rounds, _ := strconv.Atoi(os.Getenv("ORYN_REDACT_ROUNDS"))
	rounds = max(rounds, 5)
	red, green := swatchOf("red", 2400), swatchOf("green", 2400)
	wrapped := answerDropper(t, omp)
	drop := wrapped + ".drop" // 有这个文件时丢掉下一条 queue_remove 的应答
	for _, kind := range []string{"普通线程", "助手", "Space"} {
		t.Run(kind, func(t *testing.T) {
			var r *steerRig
			files, up := "orynFiles", func(name string, b []byte) string { return r.uploadLibraryAs(r.id, name, b) }
			if kind == "普通线程" {
				r = newSteerRig(t, "main", wrapped)
				files, up = "orynAttachments", func(name string, b []byte) string { return r.upload(name, r.id, b).ID }
			} else {
				r = newCoordRig(t, omp, kind)
			}
			gate, i := "main", 0
			for _, when := range []string{"登记之前", "登记的同时", "登记途中", "撤回应答前后", "登记返回之后", "同时停止", "移走的应答丢失"} {
				t.Run(when, func(t *testing.T) {
					if when == "移走的应答丢失" && kind != "普通线程" {
						t.Skip("协调宿主只执行 omp 本体，丢不了应答")
					}
					read, recalled, early := 0, 0, 0
					n := rounds
					if when == "登记返回之后" { // 出过漏洞的那一种
						n *= 5
					}
					for range n {
						i++
						shot, cat := up("red.png", red), up("green.png", green)
						look, pause := fmt.Sprintf("look%d.", i), fmt.Sprintf("PAUSE%d", i)
						inline := func(b []byte, ref string) map[string]any {
							return map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(b), "orynRef": ref}
						}
						steer := func(m map[string]any) {
							m["type"] = "steer"
							got := r.cmd(m)
							require.Equal(t, true, got["success"], "%v", got)
						}
						steer(map[string]any{"message": look, "images": []any{inline(red, shot), inline(green, cat)}, files: []string{shot, cat}})
						steer(map[string]any{"message": pause})
						start := time.Now()
						opened := make(chan time.Duration, 1)
						open := func(after time.Duration) {
							time.Sleep(after)
							opened <- time.Since(start)
							close(r.llm.gate(gate))
						}
						switch when {
						case "登记之前":
							open(0)
							time.Sleep(time.Duration(rand.IntN(60)) * time.Millisecond)
						case "登记的同时":
							go open(0)
						case "登记途中":
							go open(time.Duration(rand.IntN(3000)) * time.Microsecond)
						case "撤回应答前后":
							go open(3*time.Millisecond + time.Duration(rand.IntN(40))*time.Millisecond)
						case "同时停止":
							go func() {
								time.Sleep(time.Duration(rand.IntN(40)) * time.Millisecond)
								opened <- time.Since(start)
								old := r.llm.gate(gate) // 停下之后接着读排队消息的那次请求也认这道闸门
								m := r.abortFrame()
								if m == nil {
									close(old)
									return
								}
								b, _ := json.Marshal(m)
								assert.NoError(t, r.srv.Threads.Command(context.Background(), r.id, b, func(json.RawMessage) { close(old) }))
							}()
						case "移走的应答丢失":
							require.NoError(t, os.WriteFile(drop, nil, 0o600))
						}
						asked := time.Since(start)
						rec := r.withhold(r.id, []string{shot}, []string{fmt.Sprintf("m%d", i)})
						answered := time.Since(start)
						if when == "移走的应答丢失" {
							require.NoFileExists(t, drop, "没有丢掉应答")
							require.Equal(t, "pending", string(rec.Recalls[len(rec.Recalls)-1].Status), "应答丢了却没说还在撤回")
						}
						if when == "登记返回之后" || when == "移走的应答丢失" {
							open(0)
						}
						at := <-opened
						mine := func(list []apigen.WithheldRecall) string {
							for _, x := range list {
								if x.Message == look {
									return string(x.Status)
								}
							}
							return ""
						}
						first, final := mine(rec.Recalls), ""
						require.Eventually(t, func() bool {
							var d apigen.ComposerDraft
							r.rest("GET", "/api/v1/threads/"+r.id+"/composer-draft", nil, &d, 200)
							final = mine(d.Withheld.Recalls)
							return final != "pending"
						}, 30*time.Second, 5*time.Millisecond, "第 %d 遍一直没有结果", i)
						// 去图补发的那条还在 Core 里转码时，后来的 PAUSE 可能先被读走、把模型停住：再放行一轮。真丢了的怎么放行都读不到
						var seen []steerSeen
						look2 := func(next string) func() bool {
							return func() bool {
								r.llm.mu.Lock()
								defer r.llm.mu.Unlock()
								seen = nil
								paused := false
								for _, m := range r.llm.last["main"] {
									paused = paused || strings.Contains(m.text, next)
									if strings.Contains(m.text, look) {
										seen = append(seen, m)
									}
								}
								return paused
							}
						}
						last := pause
						back := func() (n int) { // 停止时 Core 还在准备、因此丢掉的：正文还在输入框上方
							for _, c := range copies(t, r.stack, r.id) {
								if strings.Contains(c, look) {
									n++
								}
							}
							return n
						}
						returned := 0
						for turn := 1; len(seen) == 0; turn++ {
							if when == "同时停止" && turn > 1 {
								if returned = back(); returned > 0 {
									break
								}
							}
							if turn > 5 {
								r.dump(t, look)
								t.Fatalf("第 %d 遍的消息丢了", i)
							}
							if turn > 1 {
								b, _ := json.Marshal(r.cmd(map[string]any{"type": "get_queue"}))
								t.Logf("第 %d 遍第 %d 轮还没读到，在队列里=%v", i, turn, strings.Contains(string(b), look))
							}
							next := fmt.Sprintf("%s000%d", pause, turn)
							if when == "同时停止" { // 停下之后会话可能已经空闲：像网页那样发，忙时排队、空闲时开新回合
								require.Equal(t, true, r.cmd(map[string]any{"type": "prompt", "message": next, "streamingBehavior": "steer"})["success"])
							} else {
								steer(map[string]any{"message": next})
							}
							close(r.llm.gate("main/" + last))
							last = next
							if !assert.Eventually(t, look2(next), 30*time.Second, 5*time.Millisecond, "第 %d 遍的模型没有继续", i) {
								r.dump(t, next)
								t.FailNow()
							}
						}
						gate = "main/" + last
						if returned > 0 {
							require.Equal(t, 1, returned, "只还一份")
							require.Empty(t, seen, "还给主人的又被读到了")
							t.Logf("%s 第%d遍 停止时还没排进队列，还给了主人", when, i)
							continue
						}
						if when == "同时停止" {
							require.Zero(t, back(), "读到了还放回输入框")
						}
						got := colours(seen)
						leaked := slices.Contains(got, "red")
						t.Logf("%s 第%d遍 放行模型 +%.1fms 登记请求 +%.1fms 登记答复 +%.1fms；答复=%q 最终=%q 模型收到 %d 条 %v", when, i,
							ms(at), ms(asked), ms(answered), first, final, len(seen), got)
						require.Len(t, seen, 1, "%v", seen)
						want := []string{"green"}
						if leaked {
							want = []string{"red", "green"}
							require.NotEmpty(t, first, "答复没有提到它，原图却送达了")
							require.Equal(t, "read", final, "原图送达了却没有说")
							read++
						} else {
							require.Empty(t, final, "没有送达却说送达了")
							recalled++
						}
						require.Equal(t, want, got)
						if first == "pending" {
							early++
						}
					}
					t.Logf("SUM %s/%s：%d 遍，模型先读到 %d，撤回 %d，答复时还没结果 %d", kind, when, n, read, recalled, early)
				})
			}
			close(r.llm.gate(gate))
		})
	}
}

// dump 写出一条消息现在在哪：Core 的队列、会话、模型最近一次请求、控制面的登记。
func (r *steerRig) dump(t *testing.T, text string) {
	b, _ := json.Marshal(r.cmd(map[string]any{"type": "get_queue"}))
	t.Logf("队列 %s", blobRE.ReplaceAll(b, []byte("B64")))
	r.llm.mu.Lock()
	last := r.llm.last["main"]
	t.Logf("模型请求 %d 次，最近一次 %d 条用户消息", r.llm.n["main"], len(last))
	for _, m := range last[max(0, len(last)-6):] {
		t.Logf("  %.300s %v", m.text, m.images)
	}
	r.llm.mu.Unlock()
	rows, err := r.srv.Store.Q.ListEntriesAfter(t.Context(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 100000})
	require.NoError(t, err)
	for i, e := range rows {
		if i >= len(rows)-10 || bytes.Contains(e.Payload, []byte(text)) || bytes.Contains(e.Payload, []byte(`"compaction`)) {
			t.Logf("  条目 %d/%d %.400s", i, len(rows), blobRE.ReplaceAll(e.Payload, []byte("B64")))
		}
	}
	for _, table := range []string{"sent_images", "recalled_messages"} {
		var n int
		require.NoError(t, r.srv.Store.DB.QueryRow("SELECT COUNT(*) FROM "+table).Scan(&n))
		t.Logf("  %s 剩 %d 行", table, n)
	}
}

// answerDropper 包一层真实 omp：旁边有 .drop 文件时，丢掉下一条 queue_remove 的应答（Core 已经执行了）。
func answerDropper(t *testing.T, omp string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "omp")
	require.NoError(t, os.WriteFile(p, []byte(`#!/usr/bin/env python3
import os, subprocess, sys
drop = sys.argv[0] + ".drop"
p = subprocess.Popen(["`+omp+`"] + sys.argv[1:], stdout=subprocess.PIPE, bufsize=0)
out = sys.stdout.buffer
for line in iter(p.stdout.readline, b""):
    if b'"queue_remove"' in line[:400] and b'"response"' in line[:400] and os.path.exists(drop):
        os.remove(drop)
        continue
    out.write(line)
    out.flush()
sys.exit(p.wait())
`), 0o755))
	return p
}

var blobRE = regexp.MustCompile(`[A-Za-z0-9+/=]{100,}`)

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
