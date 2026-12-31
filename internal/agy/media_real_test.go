package agy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/agy/acp"
)

// 使用实际下发的模型配置和 Core 的 read，不手工拼工具结果。只把 agy 换成脚本，检查它真正收到的音视频而不是缩略图。
func TestGatewayMediaRealOmp(t *testing.T) {
	omp := coretest.SharedNatives(t, coretest.Omp(t, "../.."))
	for _, tc := range []struct{ file, source, mime string }{
		{"note.mp3", "sine=frequency=880:duration=1", "audio/mpeg"},
		{"clip.mp4", "color=blue:size=64x64:rate=5:duration=1", "video/mp4"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			home := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			file := filepath.Join(home, tc.file)
			gen := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", tc.source, file)
			out, err := gen.CombinedOutput()
			require.NoError(t, err, "%s", out)
			e := newEnv(t, fmt.Sprintf(`{"audio":true,"turns":[{"match":"CHECK-CLIP","times":1,"steps":[{"tool":{"name":"read","arguments":{"path":%q}}},{"text":"media-received"}]}]}`, file))
			node := providerNode(e.svc.roster())
			node["baseUrl"] = e.srv.URL + "/v1"
			models, err := json.Marshal(msg{"providers": msg{"antigravity": node}})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(home, "models.yml"), models, 0600))
			cmd := exec.CommandContext(ctx, omp, "--no-tools", "--tools", "read", "--no-extensions", "--no-skills", "--no-lsp", "--no-rules", "--model", "antigravity/gemini-4-carbon", "-p", "CHECK-CLIP")
			cmd.Dir = home
			cmd.Env = []string{"HOME=" + home, "PI_CODING_AGENT_DIR=" + home, "PATH=" + os.Getenv("PATH"), "PI_NO_TITLE=1"}
			out, err = cmd.CombinedOutput()
			require.NoError(t, err, "Core: %.1500s", out)
			require.Contains(t, string(out), "media-received")
			require.Len(t, e.opened(), 1, "送回媒体不应重建对话")
			var sent []byte
			for _, frame := range e.frames("session/prompt") {
				var prompt acp.PromptRequest
				require.NoError(t, json.Unmarshal(frame, &prompt))
				for _, b := range prompt.Prompt {
					var data string
					switch {
					case b.Type == "audio" && b.MimeType == tc.mime:
						data = b.Data
					case b.Type == "resource" && b.Resource != nil && b.Resource.MimeType == tc.mime:
						data = b.Resource.Blob
					default:
						continue
					}
					require.Nil(t, sent, "原件只能送一次")
					sent, err = base64.StdEncoding.DecodeString(data)
					require.NoError(t, err)
				}
			}
			want, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Len(t, sent, len(want))
			require.Equal(t, want, sent)
		})
	}
}
