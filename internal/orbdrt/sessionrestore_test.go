package orbdrt

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 写回会话：整目录替换、保留原文；末尾按叶子接上说明，没有结果的工具调用先补上出错的结果；缺的图片报出来。
// 流不完整或条目名不对时，已有的会话不动。
func TestRestoreSessions(t *testing.T) {
	s := wsStart(t)
	threads := s.rt.threadsDir()
	sha := strings.Repeat("a", 64)
	main := `{"type":"session","version":3,"id":"s1","cwd":"/w"}` + "\n" +
		`{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":[{"type":"image","data":"blob:sha256:` + sha + `"}]}}` + "\n" +
		`{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","content":[{"type":"toolCall","id":"tc1","name":"bash","arguments":{}}]}}` + "\n"
	sub := `{"type":"session","version":3,"id":"s2","cwd":"/w"}` + "\n"
	pack := func(files ...string) []byte {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for i := 0; i < len(files); i += 2 {
			require.NoError(t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: files[i], Mode: 0o644, Size: int64(len(files[i+1]))}))
			_, err := tw.Write([]byte(files[i+1]))
			require.NoError(t, err)
		}
		require.NoError(t, tw.Close())
		return b.Bytes()
	}
	wsWrite(t, filepath.Join(threads, "T-1", "stale.jsonl"), "old\n", 0o644)
	body := pack("T-1/2026_a.jsonl", main, "T-1/2026_a/task.jsonl", sub, "T-2/2026_b.jsonl", sub)

	for _, bad := range [][]byte{body[:700], pack("T-1/../../x", "x"), pack("T-1", "x")} {
		_, err := s.rt.restoreSessions(bytes.NewReader(bad), time.Now())
		require.Error(t, err)
		assert.FileExists(t, filepath.Join(threads, "T-1", "stale.jsonl"))
	}

	for range 2 { // 可以重来
		res, err := s.rt.restoreSessions(bytes.NewReader(body), time.Now())
		require.NoError(t, err)
		assert.Equal(t, 3, res.Files)
		assert.Equal(t, map[string][]string{"T-1": {sha}}, res.MissingBlobs)
	}
	assert.NoFileExists(t, filepath.Join(threads, "T-1", "stale.jsonl"))
	got, err := os.ReadFile(filepath.Join(threads, "T-1", "2026_a", "task.jsonl"))
	require.NoError(t, err)
	assert.Equal(t, sub, string(got), "子 agent 的会话原样")
	got, err = os.ReadFile(filepath.Join(threads, "T-1", "2026_a.jsonl"))
	require.NoError(t, err)
	rest, ok := strings.CutPrefix(string(got), main)
	require.True(t, ok, "原文在前")
	lines := strings.Split(strings.TrimSpace(rest), "\n")
	require.Len(t, lines, 2)
	var tool, note struct {
		ID, ParentID, Type, CustomType, Content string
		Display                                 bool
		Message                                 struct {
			Role, ToolCallID string
			IsError          bool
		}
	}
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &tool))
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &note))
	assert.Equal(t, "a1", tool.ParentID)
	assert.Equal(t, "tc1", tool.Message.ToolCallID)
	assert.True(t, tool.Message.IsError)
	assert.Equal(t, tool.ID, note.ParentID)
	assert.Equal(t, "custom_message", note.Type)
	assert.Equal(t, renewedCustomType, note.CustomType)
	assert.True(t, note.Display)
	assert.Contains(t, note.Content, codeLostText)
	assert.Contains(t, note.Content, "local:// files and the full text of long tool outputs are gone")
	assert.NoDirExists(t, filepath.Join(s.rt.tmpDir(), "session-restore"))

	// 带着附属文件的：放回原处、修改时间不变，说明里不再说它们没了
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	at := time.UnixMilli(1700000000123)
	require.NoError(t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "T-1/2026_a.jsonl", Mode: 0o644, Size: int64(len(main))}))
	_, _ = tw.Write([]byte(main))
	require.NoError(t, tw.WriteHeader(&tar.Header{Format: tar.FormatPAX, Typeflag: tar.TypeReg, Name: "T-1/2026_a/local/plan.md", Mode: 0o644, Size: 4, ModTime: at, PAXRecords: map[string]string{keptFileRecord: "1"}}))
	_, _ = tw.Write([]byte("plan"))
	lost := `["2026_a/local/lost.md"]`
	require.NoError(t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: ".skipped/T-1", Mode: 0o600, Size: int64(len(lost))}))
	_, _ = tw.Write([]byte(lost))
	require.NoError(t, tw.Close())
	_, err = s.rt.restoreSessions(&b, time.Now())
	require.NoError(t, err)
	st, err := os.Stat(filepath.Join(threads, "T-1", "2026_a", "local", "plan.md"))
	require.NoError(t, err)
	assert.Equal(t, at.UnixMilli(), st.ModTime().UnixMilli())
	got, err = os.ReadFile(filepath.Join(threads, "T-1", "2026_a.jsonl"))
	require.NoError(t, err)
	assert.Contains(t, string(got), "are back at the same addresses")
	assert.NotContains(t, string(got), "tool outputs are gone")
	assert.Contains(t, string(got), "2026_a/local/lost.md", "写明哪一个没放回来")
}
