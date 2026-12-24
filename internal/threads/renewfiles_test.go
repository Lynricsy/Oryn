package threads

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type savedFiles struct {
	files   map[string]string
	skipped []string
}

func (f savedFiles) Each(_ context.Context, _ string, fn func(string, int64, time.Time, io.Reader) error) ([]string, error) {
	for p, c := range f.files {
		if err := fn(p, int64(len(c)), time.UnixMilli(1), strings.NewReader(c)); err != nil {
			return nil, err
		}
	}
	return f.skipped, nil
}

func (savedFiles) CarryCode(context.Context, string, string) (string, error) { return "", nil }

// 列会话文件之后才建的转录也会被当成附属文件存下一份：写回时以入库的为准，同一路径不写两遍；没能写回的另外列出。
func TestWriteSessionsKeepsTranscripts(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	_, err := f.st.DB.ExecContext(f.ctx, `INSERT INTO entries (thread_id, seq, file, entry_id, type, payload) VALUES (?, 1, 'a/sub.jsonl', 'e1', 'message', '{"id":"e1"}')`, th.id)
	require.NoError(t, err)
	f.s.SetSessionFiles(savedFiles{files: map[string]string{"a/sub.jsonl": "stale", "a/local/n.md": "note"}, skipped: []string{"a/local/x.md"}})
	for _, listSkipped := range []bool{true, false} { // 较早的 orbd 遇到不认识的条目会拒绝整个写回
		var out bytes.Buffer
		require.NoError(t, f.s.writeSessions(f.ctx, &out, []string{th.id}, listSkipped, ""))
		want := map[string]string{
			th.id + "/a/sub.jsonl":  "{\"id\":\"e1\"}\n",
			th.id + "/a/local/n.md": "note",
		}
		if listSkipped {
			want[".skipped/"+th.id] = `["a/local/x.md"]`
		}
		assert.Equal(t, want, tarFiles(t, &out))
	}
}

func tarFiles(t *testing.T, r io.Reader) map[string]string {
	t.Helper()
	got := map[string]string{}
	for tr := tar.NewReader(r); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return got
		}
		require.NoError(t, err)
		b, err := io.ReadAll(tr)
		require.NoError(t, err)
		require.NotContains(t, got, h.Name)
		got[h.Name] = string(b)
	}
}
