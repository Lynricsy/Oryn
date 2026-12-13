package orbdrt

import (
	"bytes"
	"io"
	"testing"
)

func BenchmarkAgentStdout(b *testing.B) {
	// 一批帧共用解码器与队列，避免把进程启动成本算到每一帧上。
	const batch = 128
	data := bytes.Repeat([]byte(`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"text_delta","delta":"hello"}}`+"\n"), batch)
	th := &thread{r: &Runtime{}, poke: make(chan struct{}, 1)}
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		p := proc{stdoutDone: make(chan struct{})}
		p.readStdout(th, bytes.NewReader(data))
		if len(th.out.items) != batch {
			b.Fatal("incomplete frame batch")
		}
		th.out.ack(th.out.seq)
		<-th.poke
	}
}

func BenchmarkAgentWriteLine(b *testing.B) {
	// ReadLine 去掉行尾换行，返回调用方持有的切片。
	line := bytes.Repeat([]byte("x"), 4097)
	frame := line[:len(line)-1]
	for b.Loop() {
		if err := writeLine(io.Discard, frame); err != nil {
			b.Fatal(err)
		}
	}
}

func TestAgentStdoutReplayAfterAck(t *testing.T) {
	const proposal = `{"type":"plan_proposal","title":"review"}`
	const request = `{"type":"extension_ui_request","method":"ask","id":"Q"}`
	th := &thread{r: &Runtime{}}
	p := &proc{stdoutDone: make(chan struct{})}
	p.ui.observeIn([]byte(`{"type":"plan_approval","id":"a"}`))
	const stream = proposal + "\n" + request + "\n" +
		`{"type":"response","id":"a","success":true}` + "\n" +
		`{"type":"message_update","message":{"role":"assistant"}}` + "\n"
	p.readStdout(th, bytes.NewBufferString(stream))
	var wire bytes.Buffer
	for _, it := range th.out.items {
		if err := writeLine(&wire, it.data); err != nil {
			t.Fatal(err)
		}
	}
	if wire.String() != stream {
		t.Fatalf("forwarded bytes = %q, want %q", wire.String(), stream)
	}
	th.out.ack(th.out.seq)
	th.replayUI(p)
	if len(th.out.items) != 1 || string(th.out.items[0].data) != request {
		t.Fatalf("expected only the outstanding request after replay, got %v", th.out.items)
	}
}
