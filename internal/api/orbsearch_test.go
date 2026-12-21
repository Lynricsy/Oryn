package api

import (
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestOrbSearchDoesNotWake(t *testing.T) {
	e := newServicesEnv(t)
	id := ids.Orb()
	require.NoError(t, e.st.Q.CreateOrb(t.Context(), db.CreateOrbParams{ID: id, ProviderID: "prov_1", Type: "small", State: orbs.StateFrozen, StateChangedAt: 1, TokenHash: "h-" + id, CreatedAt: 1}))
	res, body := e.do(http.MethodGet, "/api/v1/orbs/"+id+"/fs/search?q=foo&bg=false")
	require.Equal(t, http.StatusConflict, res.StatusCode, string(body))
	require.Equal(t, "orb_not_ready", errCode(t, body))
	cur, err := e.svc.Get(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, orbs.StateFrozen, cur.State)
	require.Nil(t, cur.LastUserInteractionAt)
}

func TestOrbSearchProxyMissingRg(t *testing.T) {
	o := newRawOrbd(t, func(c net.Conn) {
		_, _ = io.WriteString(c, "HTTP/1.1 501 Not Implemented\r\nContent-Type: application/json\r\nContent-Length: 25\r\n\r\n"+`{"code":"rg_unavailable"}`)
	})
	srv := proxyServer(t, o, "/fs/search", orbProxyOpt{bg: true})
	res, body := doGet(t, srv.URL+"/?q=--ignore", nil)
	require.Equal(t, http.StatusNotImplemented, res.StatusCode, string(body))
	require.Equal(t, "rg_unavailable", errCode(t, body))
	require.Equal(t, "/fs/search?q=--ignore", (<-o.reqs).RequestURI)
}
