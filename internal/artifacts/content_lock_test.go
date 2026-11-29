package artifacts

import (
	"context"
	"io"
	"mime/multipart"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 导入读 multipart 请求体期间不持内容锁：慢上传卡在读体时，内容清理能拿到写锁并跑完，不会把后续写入一起挡住。
// 读完后落下的内容被钉住到引用行提交，提交后撤销。
func TestImportSlowUploadWithoutContentLock(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	type result struct {
		a   Artifact
		err error
	}
	done := make(chan result, 1)
	go func() {
		a, err := e.s.Import(ctx, multipart.NewReader(pr, mw.Boundary()), ImportParams{})
		done <- result{a, err}
	}()
	part, err := mw.CreateFormFile(EntryHTML, EntryHTML) // 头部写进管道，Import 的 NextPart 读走后返回
	require.NoError(t, err)
	_, err = part.Write([]byte("<html><body>slow "))
	require.NoError(t, err)
	// 这次写入只能被读正文的一方（spool）读走：它返回时 Import 正卡在读请求体
	_, err = part.Write([]byte("upload "))
	require.NoError(t, err)

	require.True(t, e.s.contentMu.TryLock(), "读请求体期间不持内容读锁")
	e.s.contentMu.Unlock()
	e.s.Purge(ctx)

	_, err = part.Write([]byte("done</body></html>"))
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	require.NoError(t, pw.Close())
	r := <-done
	require.NoError(t, r.err)
	assert.Equal(t, "<html><body>slow upload done</body></html>", readFile(t, e.s, r.a.ID, 1, EntryHTML))
	assert.Empty(t, e.s.pins, "引用行提交后撤销钉住")
}

// 上传新版本（stage 读来源）期间同样不持内容锁；读完后照常写成新版本。
func TestUploadVersionSlowBodyWithoutContentLock(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := mkDocx(t, e)
	body := docxV(t, 2)
	pr, pw := io.Pipe()
	type result struct {
		a   Artifact
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := e.s.UploadVersion(ctx, a.ID, 1, pr)
		done <- result{out, err}
	}()
	half := len(body) / 2
	_, err := pw.Write(body[:half]) // 返回时 stage 正在读请求体
	require.NoError(t, err)

	require.True(t, e.s.contentMu.TryLock(), "读请求体期间不持内容读锁")
	e.s.contentMu.Unlock()
	e.s.Purge(ctx)

	_, err = pw.Write(body[half:])
	require.NoError(t, err)
	require.NoError(t, pw.Close())
	r := <-done
	require.NoError(t, r.err)
	assert.Equal(t, 2, r.a.Version)
	assert.Equal(t, string(body), readFile(t, e.s, a.ID, 2, EntryDocx))
	assert.Empty(t, e.s.pins, "引用行提交后撤销钉住")
}
