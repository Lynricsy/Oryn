package notify

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/pushproto"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/stretchr/testify/require"
)

func askEvent(id string) threads.InputEvent {
	return threads.InputEvent{ThreadID: id, RequestID: "r1", Frame: frame(map[string]any{"method": "form", "html": `<form><fieldset><legend>放哪里？</legend><label><input type="radio" name="s" value="a"> 本机</label><label><input type="radio" name="s" value="b"> 云端</label></fieldset></form>`})}
}

func TestAskDuringDelay(t *testing.T) {
	f := newFixture(t)
	ev := askEvent(f.thread("位置"))
	f.s.InputRequested(ev)
	f.advance(defaultInputDelay - time.Millisecond)
	f.s.AskRecognized(ev)
	f.advance(time.Millisecond)
	notes := f.out.Notes()
	require.Len(t, notes, 1)
	require.NotNil(t, notes[0].Request)
	require.NotNil(t, notes[0].QuickAnswer)
	require.Len(t, notes[0].QuickAnswer.Options, 2)
}

func TestAskAfterDelivery(t *testing.T) {
	f := newFixture(t)
	g := newFakeGateway(t, f.clock)
	f.useGateway(g.origin())
	_, err := f.s.CreatePushSubscription(f.ctx, gatewayInput(g.origin(), testGrant, pushClient(t)), Owner{}, "")
	require.NoError(t, err)
	ev := askEvent(f.thread("位置"))
	b := newTestBot(t)
	f.linked(b)
	rec := newPushRecorder(t)
	client := f.webpushClient(rec.srv.URL + "/push/1")
	n := f.inputNotification(ev.ThreadID, ev.RequestID, ev.Frame)
	require.Nil(t, f.out.Notes()[0].Request)
	require.Equal(t, 3, f.deliverDue())
	rec.next(t, client)
	next(t, b, "sendMessage")
	before := f.deliveries(n.ID)
	f.s.AskRecognized(ev)
	f.s.AskRecognized(ev)
	f.flush()
	notes := f.out.Notes()
	require.Len(t, notes, 2)
	require.Equal(t, n.ID, notes[1].ID)
	require.NotNil(t, notes[1].Request)
	require.NotNil(t, notes[1].QuickAnswer)
	edit := next(t, b, "editMessageText")
	require.Contains(t, edit.Str("text"), "放哪里")
	require.Len(t, edit.Buttons(), 2)
	require.Len(t, f.notifications(), 1)
	require.Equal(t, before, f.deliveries(n.ID))
	require.Zero(t, f.deliverDue())
	require.Empty(t, b.Drain())
	require.Empty(t, rec.reqs)
	pushes := g.requests(pushproto.PathPush)
	require.Len(t, pushes, 1)
	require.Equal(t, n.ID, pushes[0].Body["id"])
}

func TestAskReplayedAfterRestart(t *testing.T) {
	f := newFixture(t)
	ev := askEvent(f.thread("位置"))
	n := f.inputNotification(ev.ThreadID, ev.RequestID, ev.Frame)
	f.s = f.newService()
	ev.Ask = true
	ev.Frame = append(ev.Frame[:len(ev.Frame)-1], []byte(`,"orynAt":100}`)...)
	f.s.InputRequested(ev)
	f.flush()
	require.Len(t, f.notifications(), 1)
	notes := f.out.Notes()
	require.Len(t, notes, 2)
	require.Equal(t, n.ID, notes[1].ID)
	require.NotNil(t, notes[1].QuickAnswer)
}

func TestAskNeverRestoresClosed(t *testing.T) {
	for _, mode := range []string{"cancelled", "answered", "deleted", "different"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			ev := askEvent(f.thread("位置"))
			f.s.InputRequested(ev)
			if mode != "cancelled" {
				f.flush()
			}
			switch mode {
			case "deleted":
				_, err := f.st.DB.Exec(`DELETE FROM threads WHERE id=?`, ev.ThreadID)
				require.NoError(t, err)
			case "different":
				ev.Frame = json.RawMessage(`{"type":"extension_ui_request","method":"form","id":"r1","html":"different"}`)
			default:
				f.s.InputResolved(ev.ThreadID, ev.RequestID)
			}
			old := len(f.out.Notes())
			f.s.AskRecognized(ev)
			f.flush()
			require.Len(t, f.out.Notes(), old)
			for _, n := range f.notifications() {
				require.Nil(t, questionFrame(n))
				require.Nil(t, QuickAnswer(n))
			}
		})
	}
}
