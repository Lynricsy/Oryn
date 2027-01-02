package orbdrt

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 真 Xvnc 自己取走、释放剪贴板。只在独立显示上测试，绝不读当前桌面。
func clipDisplay(t *testing.T) (string, string) {
	t.Helper()
	bin, err := realLookPath("Xvnc")
	if err != nil {
		t.Skip("Xvnc not installed")
	}
	rfb := filepath.Join(t.TempDir(), "rfb")
	cmd := exec.Command(bin, "-displayfd", "1", "-noreset", "-nolisten", "tcp", "-rfbport", "-1", "-rfbunixpath", rfb, "-SecurityTypes", "None", "-SetPrimary=0", "-SendPrimary=0")
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	var display int
	_, err = fmt.Fscanln(out, &display)
	require.NoError(t, err)
	return fmt.Sprintf("/tmp/.X11-unix/X%d", display), rfb
}

func TestDeskClipboard(t *testing.T) {
	sock, rfb := clipDisplay(t)
	var logs bytes.Buffer
	d := &desktop{log: slog.New(slog.NewTextHandler(&logs, nil))}
	read := func(target string) []byte {
		x, err := newSelection(sock)
		require.NoError(t, err)
		defer x.c.Close()
		v, err := x.read(x.atom(target), clipLimit)
		if err != nil {
			return nil
		}
		return bytes.Join(v.parts, nil)
	}
	copyData := func(values map[string]string) {
		x, err := newSelection(sock)
		require.NoError(t, err)
		data := clipData{}
		for k, v := range values {
			a := x.atom(k)
			data[a] = clipValue{a, 8, [][]byte{[]byte(v)}}
		}
		require.True(t, x.claim(nil, data, false))
	}
	// 每一轮新开一条真实 RFB 连接。旧式 ClientCutText 在 X 上和扩展剪贴板一样由服务器窗口持有。
	run := func(action func(*deskInput)) {
		conn, err := net.DialTimeout("unix", rfb, time.Second)
		require.NoError(t, err)
		defer conn.Close()
		require.NoError(t, conn.SetDeadline(time.Now().Add(4*time.Second)))
		consume := func(n int64) {
			_, err := io.CopyN(io.Discard, conn, n)
			require.NoError(t, err)
		}
		consume(12)
		_, err = io.WriteString(conn, "RFB 003.008\n")
		require.NoError(t, err)
		consume(2)
		_, err = conn.Write([]byte{1, 1})
		require.NoError(t, err)
		consume(4 + 20)
		var n uint32
		require.NoError(t, binary.Read(conn, binary.BigEndian, &n))
		consume(int64(n))
		in := &deskInput{Conn: conn, desk: d, sock: sock}
		defer in.finish()
		action(in)
	}
	borrow := func(in *deskInput) {
		t.Helper()
		var stream bytes.Buffer
		stream.Write([]byte{128, 0, 0, 4})
		stream.WriteString("save")
		stream.Write([]byte{0, 0, 0, 9, 6, 0, 0, 0, 0, 0, 0, 1, 'x'})
		_, err := in.ReadFrom(&stream)
		require.NoError(t, err)
		require.Eventually(t, func() bool { return string(read("UTF8_STRING")) == "x" }, time.Second, 5*time.Millisecond)
	}
	t.Run("断线归还全部格式", func(t *testing.T) {
		values := map[string]string{"UTF8_STRING": "原文", "text/html": "<b>原文</b>", "image/png": "\x89PNG\x00\xff", "text/uri-list": "file:///tmp/test\r\n"}
		copyData(values)
		for range 3 {
			run(borrow)
			for k, v := range values {
				require.Equal(t, []byte(v), read(k), k)
			}
		}
	})
	t.Run("双向 INCR 多个分片和尾块", func(t *testing.T) {
		image := strings.Repeat("\x89PNG\x00\xff", 200001)
		copyData(map[string]string{"image/png": image})
		for range 2 {
			run(borrow)
			require.True(t, bytes.Equal([]byte(image), read("image/png")))
		}
	})
	t.Run("xclip 的 INCR 头没有长度下界", func(t *testing.T) {
		bin, err := realLookPath("xclip")
		if err != nil {
			t.Skip("xclip not installed")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := func(args ...string) *exec.Cmd {
			c := exec.CommandContext(ctx, bin, append([]string{"-selection", "clipboard", "-target", "image/png"}, args...)...)
			c.Env = append(os.Environ(), "DISPLAY=:"+strings.TrimPrefix(filepath.Base(sock), "X"))
			return c
		}
		image := bytes.Repeat([]byte("\x89PNG\xfe\x00\x01"), 200003)
		src := cmd("-quiet", "-i")
		src.Stdin = bytes.NewReader(image)
		require.NoError(t, src.Start())
		defer func() {
			_ = src.Process.Kill()
			_ = src.Wait()
		}()
		require.Eventually(t, func() bool {
			out, err := cmd("-o").Output()
			return err == nil && bytes.Equal(image, out)
		}, time.Second, 10*time.Millisecond)
		run(borrow)
		out, err := cmd("-o").Output()
		require.NoError(t, err)
		require.True(t, bytes.Equal(image, out))
	})
	t.Run("明确发送和之后的新复制", func(t *testing.T) {
		run(func(in *deskInput) { in.command([]byte("put:直接发")) })
		require.Equal(t, "直接发", string(read("UTF8_STRING")))
		run(func(in *deskInput) {
			borrow(in)
			copyData(map[string]string{"UTF8_STRING": "新的"})
			in.command([]byte("restore"))
		})
		require.Equal(t, "新的", string(read("UTF8_STRING")))
	})
	t.Run("密码和超限内容不留副本", func(t *testing.T) {
		for _, data := range []map[string]string{
			{"UTF8_STRING": "fixture", "x-kde-passwordManagerHint": "secret"},
			{"UTF8_STRING": "preview", "text/html": strings.Repeat("a", clipLimit+1)},
		} {
			copyData(data)
			run(borrow)
			require.Eventually(t, func() bool { return read("UTF8_STRING") == nil }, time.Second, 5*time.Millisecond)
		}
		require.Equal(t, 1, strings.Count(logs.String(), "clipboard limit"))
		require.NotContains(t, logs.String(), "fixture")
		require.NotContains(t, logs.String(), "preview")
	})
}
