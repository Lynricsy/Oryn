package orbdrt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func TestSpotlightRead(t *testing.T) {
	r := &Runtime{home: t.TempDir()}
	dir := filepath.Join(r.threadsDir(), "thread", "session", "local")
	require.NoError(t, os.MkdirAll(dir, 0700))
	p := apigen.LinkCtlSpotlightReadParams{ThreadID: "thread", Session: "session", Log: "1.log"}
	data := strings.Repeat("文", (4<<20)/3+1)
	require.NoError(t, os.WriteFile(filepath.Join(dir, p.Log), []byte(data), 0600))
	got, err := r.spotlightRead(p)
	require.NoError(t, err)
	assert.True(t, got.Truncated)
	assert.Equal(t, data[:len(data)-3], got.Text)
	for _, name := range []string{"../1.log", "prompt.md", "1.log:raw", `..\1.log`} {
		p.Log = name
		_, err := r.spotlightRead(p)
		assert.Error(t, err, name)
	}
	p.Log = "2.log"
	if err := os.Symlink("1.log", filepath.Join(dir, p.Log)); err == nil {
		_, err = r.spotlightRead(p)
		assert.Error(t, err)
	}
}
