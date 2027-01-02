package desktop

import (
	"io"
	"net"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

func TestDesktopWSClipboard(t *testing.T) {
	w := newWSEnv(t)
	o := w.orb("")
	peers := make(chan net.Conn, 1)
	w.fo.deskPeer = peers
	c, _, err := websocket.Dial(w.ctx, w.url(o, w.ticket(web("s1")))+"&clipboard=1", nil)
	require.NoError(t, err)
	defer c.CloseNow()
	peer := <-peers
	defer peer.Close()
	kind, data, err := c.Read(w.ctx)
	require.NoError(t, err)
	require.Equal(t, websocket.MessageText, kind)
	require.Equal(t, "clipboard=1:display-a", string(data))
	require.NoError(t, c.Write(w.ctx, websocket.MessageText, []byte("save")))
	require.NoError(t, c.Write(w.ctx, websocket.MessageBinary, []byte{6, 0}))
	got := make([]byte, 14)
	_, err = io.ReadFull(peer, got)
	require.NoError(t, err)
	require.Equal(t, "\x80\x00\x00\x04save\x00\x00\x00\x02\x06\x00", string(got))
}
