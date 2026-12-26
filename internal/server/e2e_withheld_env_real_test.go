package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

// 附件是环境磁盘上的文件，会随磁盘到别的环境去：连环境一起 fork、换环境、闲置保存后恢复。打码不论在搬之前（那时环境停着，
// 删不到）还是之后，每个环境里没有遮住的那份都要删掉，先于新消息交给 agent；没打码的图照旧在。
func TestE2EWithheldCopyFollowsEnvironmentRealOmp(t *testing.T) {
	for _, how := range []string{"连环境fork", "换环境", "保存后恢复"} {
		for _, when := range []string{"搬之前打码", "搬之后打码"} {
			t.Run(how+"/"+when, func(t *testing.T) {
				r := newSteerRig(t, "main")
				sameHome(t)
				source := r.id
				got := r.cmd(map[string]any{"type": "steer", "message": "look.", "orynAttachments": []string{r.att["red"], r.att["green"]}})
				require.Equal(t, true, got["success"], "%v", got)
				r.read("main", "look.", "look.")
				r.idle(r.id)
				onDisk := func(orb, hue string) bool {
					_, err := os.Stat(filepath.Join(r.drv.HomeDir(orb), ".oryn", "attachments", source, r.att[hue]))
					return err == nil
				}
				require.True(t, onDisk(r.orb, "red") && onDisk(r.orb, "green"))
				stop := func() {
					r.rest("POST", "/api/v1/orbs/"+r.orb+"/pause", map[string]string{"mode": "stop"}, nil, 202)
					r.waitOrb(r.orb, func(o apigen.Orb) bool { return o.State == apigen.OrbStateStopped }, "停机")
					require.Eventually(t, func() bool { return len(pidsUnder(r.drv.HomeDir(r.orb))) == 0 }, 90*time.Second, 20*time.Millisecond, "omp 没有退出")
				}
				before := when == "搬之前打码"
				if before {
					stop()
					r.redact()
					require.True(t, onDisk(r.orb, "red"), "环境停着，删不到")
				}

				first := r.orb
				moved := func() { // 等线程到了另一台环境
					r.t.Helper()
					from := r.orb
					r.orb = r.waitThread(r.id, 120*time.Second, func(v threadView) bool { return v.OrbID != "" && v.OrbID != from }).OrbID
				}
				switch how {
				case "连环境fork":
					var out struct {
						Thread threadView `json:"thread"`
					}
					r.rest("POST", "/api/v1/threads/"+r.id+"/fork", map[string]any{"env": "copy"}, &out, 201)
					r.id = out.Thread.ID
					r.orb = r.waitThread(r.id, 120*time.Second, func(v threadView) bool { return v.OrbID != "" }).OrbID
					require.NotEqual(t, first, r.orb)
				case "换环境":
					r.rest("POST", "/api/v1/orbs/"+r.orb+"/swap", map[string]any{"type": "medium"}, nil, 202)
					moved()
				case "保存后恢复":
					if !before {
						stop()
					}
					r.reclaim(r.id)
					require.NoError(t, r.srv.Store.Q.DeleteCopiesOfDeletedOrbs(context.Background()), "每小时的清理")
					r.rest("POST", "/api/v1/threads/"+r.id+"/workspace/restore", nil, nil, http.StatusAccepted)
					r.orb = ""
					moved()
				}
				r.idle(r.id)
				if !before {
					require.True(t, onDisk(r.orb, "red"), "图随磁盘过来了")
					r.redact()
					orbs := []string{r.orb}
					if how == "连环境fork" {
						orbs = append(orbs, first)
					}
					for _, orb := range orbs {
						require.Eventually(t, func() bool { return !onDisk(orb, "red") }, 30*time.Second, 20*time.Millisecond, "没有遮住的图还在磁盘上")
					}
				}
				got = r.cmd(map[string]any{"type": "prompt", "message": "after."})
				require.Equal(t, true, got["success"], "%v", got)
				require.Eventually(t, func() bool { return len(r.all("after.")) > 0 }, 60*time.Second, 5*time.Millisecond, "模型没有收到新消息")
				assert.False(t, onDisk(r.orb, "red"), "新消息交给 agent 时没有遮住的图还在磁盘上")
				assert.True(t, onDisk(r.orb, "green"), "没打码的图不动")
			})
		}
	}
}

// reclaim 把停着的环境保存下来并删掉，如同闲置到期。
func (r *stack) reclaim(id string) {
	r.t.Helper()
	r.srv.WorkspaceArchives.SetWorkspace(config.Workspace{ReclaimAfter: config.Duration(time.Millisecond)})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.srv.WorkspaceArchives.Run(ctx)
	r.waitThread(id, 120*time.Second, func(v threadView) bool { return v.OrbID == "" })
	r.srv.WorkspaceArchives.SetWorkspace(config.Workspace{})
}

// sameHome 让会话搬到别的环境后照常打开：真实环境里家目录总是同一个路径，这里每台不同，omp 会先问要不要换目录。启动 omp 前把会话里
// 别的环境的路径换成自己的（一样长，偏移不变）。
func sameHome(t *testing.T) {
	t.Helper()
	wrap := os.Getenv("ORYN_AGENT_BIN")
	b, err := os.ReadFile(wrap)
	require.NoError(t, err)
	const fix = `find "$HOME/.oryn" -name '*.jsonl' -print0 2>/dev/null | xargs -0r perl -0777 -i -pe 'BEGIN { ($o) = $ENV{HOME} =~ m{orbs/(orb-\w+)/home} } s{orbs/orb-\w+/home}{orbs/$o/home}g'` + "\n"
	shebang, rest, _ := strings.Cut(string(b), "\n")
	require.NoError(t, os.WriteFile(wrap, []byte(shebang+"\n"+fix+rest), 0o755))
}
