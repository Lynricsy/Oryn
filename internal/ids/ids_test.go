package ids

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFormats(t *testing.T) {
	assert.Regexp(t, regexp.MustCompile(`^T-[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-`), Thread())
	assert.Regexp(t, regexp.MustCompile(`^orb-[0-9a-z]{26}$`), Orb())
	assert.Regexp(t, regexp.MustCompile(`^oryn-snap-[0-9a-z]{26}$`), Snapshot())
	assert.Regexp(t, regexp.MustCompile(`^prj_[0-9A-Z]{26}$`), New("prj"))
	assert.Regexp(t, regexp.MustCompile(`^afl_[0-9A-Z]{26}$`), AssistantFile())
	assert.Regexp(t, regexp.MustCompile(`^bpf_[0-9A-Z]{26}$`), BrowserProfile())
	assert.Regexp(t, regexp.MustCompile(`^bpx_[0-9A-Z]{26}$`), BrowserProxy())
	tok := Token("opv")
	assert.Regexp(t, regexp.MustCompile(`^opv_[A-Za-z0-9_-]{43}$`), tok)
	assert.Equal(t, "opv", TokenPrefix(tok))
	assert.Len(t, Hash(tok), 64)
	rt := RunnerToken()
	assert.Regexp(t, regexp.MustCompile(`^ort_[A-Za-z0-9_-]{43}$`), rt)
	assert.Equal(t, "ort", TokenPrefix(rt))
}

func TestIsThread(t *testing.T) {
	id := Thread()
	if !IsThread(id) {
		t.Errorf("IsThread(%q) = false", id)
	}
	for _, bad := range []string{"", "T-", id[2:], id + "0", "x" + id, "T-{" + id[2:] + "}", "T-urn:uuid:" + id[2:],
		"T-" + strings.Repeat("a", 36), "T-synthetic-credential-0123456789abcdef"} {
		if IsThread(bad) {
			t.Errorf("IsThread(%q) = true", bad)
		}
	}
}

func TestULIDMonotonic(t *testing.T) {
	prev := New("job")
	for range 1000 {
		next := New("job")
		assert.Greater(t, next, prev, "同一毫秒内也必须递增")
		prev = next
	}
}
