package api_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProjectContentSearch(t *testing.T) {
	e := newRepoEnv(t)
	dev := h2DeviceToken(t, e)
	base := "/api/v1/projects/" + readyRepoProject(t, e, dev) + "/search?"
	r := e.do("GET", base+"commit=main&q=ACME", dev, nil)
	require.Equal(t, 200, r.status, string(r.body))
	require.JSONEq(t, `{"files":[{"path":"README.md","matches":[{"line":1,"col":3,"text":"# acme/widgets"}]}],"truncated":false}`, string(r.body))
	for _, query := range []string{"commit=--help&q=x", "commit=main&q=x&path=../other", "commit=main&q=x&limit=0", "commit=main&q=%0A", "commit=main&q=", "q=x"} {
		r := e.do("GET", base+query, dev, nil)
		require.Equal(t, 400, r.status, "%s: %s", query, r.body)
	}
}
