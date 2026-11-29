package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/artifacts/office"
)

// tmpEntries 返回内容存储临时目录里的文件数。
func tmpEntries(t *testing.T, e *env) int {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(e.s.c.dir, ".tmp"))
	require.NoError(t, err)
	return len(ents)
}

// 旧格式转换期间不持内容读锁：转换阻塞时内容清理能拿到写锁并跑完、其他写入照常；输入被钉住不被清理，
// 转换结束后撤销钉住，下一轮清理才删掉已无引用的输入。
func TestImportLegacyConvertWithoutContentLock(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	f := newFakeEngine(t, true, nil)
	f.out["docx"] = docxBytes(t)
	entered, release := make(chan struct{}), make(chan struct{})
	f.hook = func(*http.Request) {
		close(entered)
		<-release
	}
	useFakeEngine(e, f)

	const input = "\xd0\xcf\x11\xe0legacy-slow"
	sum := sha256.Sum256([]byte(input))
	inPath := e.s.c.path(hex.EncodeToString(sum[:]))
	mr := multipartOf(t, "slow.doc", input)
	type result struct {
		a   Artifact
		err error
	}
	done := make(chan result, 1)
	go func() {
		a, err := e.s.Import(ctx, mr, ImportParams{})
		done <- result{a, err}
	}()
	<-entered

	require.True(t, e.s.contentMu.TryLock(), "转换期间不持内容读锁")
	e.s.contentMu.Unlock()
	e.clk.add(2 * time.Hour)
	e.s.Purge(ctx)
	_, err := os.Stat(inPath)
	require.NoError(t, err, "钉住的输入不被清理")
	_, err = e.s.Create(ctx, CreateParams{Title: "并行写入", Type: TypeDocx, Files: []FileChange{putBytes(EntryDocx, docxV(t, 3))}})
	require.NoError(t, err, "转换期间其他写入不被挡住")

	close(release)
	r := <-done
	require.NoError(t, r.err)
	assert.Equal(t, TypeDocx, r.a.Type)
	assert.Equal(t, string(docxBytes(t)), readFile(t, e.s, r.a.ID, 1, EntryDocx))
	assert.Empty(t, e.s.pins, "转换结束后撤销钉住")

	e.s.Purge(ctx)
	_, err = os.Stat(inPath)
	assert.ErrorIs(t, err, os.ErrNotExist, "撤销钉住后，无引用的输入照常清理")
	assert.Equal(t, string(docxBytes(t)), readFile(t, e.s, r.a.ID, 1, EntryDocx), "转换结果有引用，不被清理")
}

// 转换结果超过字节上限：导入与 PDF 导出都回 too_large，临时文件不留下。
func TestOfficeConvertOutputLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	f := newFakeEngine(t, true, nil)
	big := bytes.Repeat([]byte("x"), 2048)
	f.out["docx"] = big
	f.out["pdf"] = big
	useFakeEngineCfg(e, f, office.Config{MaxOutputBytes: 1024})

	_, err := e.s.Import(ctx, multipartOf(t, "old.doc", "\xd0\xcf\x11\xe0legacy"), ImportParams{})
	require.Equal(t, CodeTooLarge, code(err))
	assert.Equal(t, 0, tmpEntries(t, e), "超限的转换结果不留临时文件")

	a := mkDocx(t, e)
	_, err = e.s.Export(ctx, a.ID, 0, ExportPDF)
	require.Equal(t, CodeTooLarge, code(err))
	assert.Equal(t, 0, tmpEntries(t, e), "超限的 PDF 不留临时文件")

	f.out["pdf"] = pdfBytes()
	exp, err := e.s.Export(ctx, a.ID, 0, ExportPDF)
	require.NoError(t, err, "名额在失败后已归还")
	assert.Equal(t, pdfBytes(), exportBytes(t, exp))
}

// 转换名额已满：等名额到期后回 rate_limited（HTTP 429），请求不打到引擎。
func TestOfficeConvertBusy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	f := newFakeEngine(t, true, nil)
	f.out["docx"] = docxBytes(t)
	f.out["pdf"] = pdfBytes()
	entered, release := make(chan struct{}), make(chan struct{})
	f.hook = func(*http.Request) {
		close(entered)
		<-release
	}
	useFakeEngineCfg(e, f, office.Config{ConvertSlots: 1, ConvertQueueWait: time.Millisecond})
	a := mkDocx(t, e)

	mr := multipartOf(t, "old.doc", "\xd0\xcf\x11\xe0legacy")
	done := make(chan error, 1)
	go func() {
		_, err := e.s.Import(ctx, mr, ImportParams{})
		done <- err
	}()
	<-entered
	_, err := e.s.Export(ctx, a.ID, 0, ExportPDF)
	require.Equal(t, CodeRateLimited, code(err))
	oe, _ := AsOpError(err)
	assert.Equal(t, http.StatusTooManyRequests, oe.Status())
	assert.Equal(t, int32(1), f.converts.Load(), "被拒的转换不打到引擎")

	close(release)
	require.NoError(t, <-done)
	f.hook = nil
	_, err = e.s.Export(ctx, a.ID, 0, ExportPDF)
	require.NoError(t, err, "名额归还后可以转换")
}
