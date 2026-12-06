package agentlink

import "testing"

func TestEncodeRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		line []byte
		want string
	}{
		{"hello", EncodeHello(7), TypeHello},
		{"start", EncodeStart(9, true), TypeStart},
		{"ack", EncodeAck(3), TypeAck},
		{"普通帧", []byte(`{"type":"message_update"}`), ""},
		{"type 不在首位", []byte(`{"id":"x","type":"oryn_link_ack"}`), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ControlType(c.line); got != c.want {
				t.Fatalf("ControlType(%s) = %q, want %q", c.line, got, c.want)
			}
		})
	}
	s, err := Decode[Start](EncodeStart(9, true))
	if err != nil || s.Seq != 9 || !s.Lost || s.Type != TypeStart {
		t.Fatalf("Decode start = %+v, %v", s, err)
	}
	h, err := Decode[Hello](EncodeHello(7))
	if err != nil || h.Rx != 7 {
		t.Fatalf("Decode hello = %+v, %v", h, err)
	}
}

func TestSplitProc(t *testing.T) {
	boot, epoch, ok := SplitProc(Proc("ab12", 3))
	if !ok || boot != "ab12" || epoch != 3 {
		t.Fatalf("SplitProc(Proc) = %q, %d, %v", boot, epoch, ok)
	}
	for _, bad := range []string{"", "ab12", ".3", "ab12.-1", "ab12.x"} {
		if _, _, ok := SplitProc(bad); ok {
			t.Errorf("SplitProc(%q) ok, want not ok", bad)
		}
	}
}
