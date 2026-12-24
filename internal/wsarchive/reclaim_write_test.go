package wsarchive

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 主人的写入与回收交错：返回成功的内容要么还在原 orb 里（没有删盘），要么在归档里。写入一律经真实的写入口登记，
// 由测试决定它落在回收的哪一步。

const savedFile = "workspace/repo/saved.txt"

func (e *reclaimEnv) save(data string) {
	e.t.Helper()
	writeFile(e.t, filepath.Join(e.homes[srcOrb], savedFile), data, 0o644)
}

func (e *reclaimEnv) begin() func() {
	e.t.Helper()
	done, err := e.life.BeginWrite(e.ctx, srcOrb)
	require.NoError(e.t, err)
	return done
}

// restore 把 srcOrb 最近一份就绪的归档真正恢复到 dstOrb（验收只核对、不展开内容）。
func (e *reclaimEnv) restore() {
	e.t.Helper()
	i := slices.IndexFunc(e.archives(srcOrb), func(a db.WorkspaceArchive) bool { return a.State == StateReady })
	require.GreaterOrEqual(e.t, i, 0, "没有就绪的归档")
	_, err := e.svc.Import(e.ctx, e.archives(srcOrb)[i].ID, dstOrb)
	require.NoError(e.t, err)
}

// survives 断言这次回收没有删盘，写入的内容还在；orb 再次闲置后照常回收，恢复出来的是写入的内容。
func (e *reclaimEnv) survives(data string) {
	e.t.Helper()
	e.kept(srcOrb)
	got, err := os.ReadFile(filepath.Join(e.homes[srcOrb], savedFile))
	require.NoError(e.t, err)
	assert.Equal(e.t, data, string(got))

	e.life.onWake, e.o.afterImport, e.o.wrapExport = nil, nil, nil
	e.exec(`UPDATE orbs SET state = 'stopped' WHERE id = ?`, srcOrb)
	assert.Equal(e.t, srcOrb, e.svc.reclaimNext(e.ctx))
	require.Equal(e.t, orbs.StateDeleting, e.orbState(srcOrb), "没有人用了：照常回收")
	e.restore()
	got, err = os.ReadFile(filepath.Join(e.homes[dstOrb], savedFile))
	require.NoError(e.t, err)
	assert.Equal(e.t, data, string(got))
}

// 写入通过了入口、还没落盘，回收才开始并跑完整个流程，之后写入落盘。
func TestReclaimWriteStartedBefore(t *testing.T) {
	e := newReclaimEnv(t)
	e.save("old")
	done := e.begin()
	e.svc.reclaimNext(e.ctx)
	e.save("new")
	done()
	e.survives("new")
}

// 写入在维护唤醒期间通过入口，导出与验收都跑完了才落盘。
func TestReclaimWriteLandsAfterExport(t *testing.T) {
	e := newReclaimEnv(t)
	e.save("old")
	var done func()
	e.o.afterImport = func(string) { done = e.begin() }
	e.svc.reclaimNext(e.ctx)
	require.NotNil(t, done)
	e.save("new")
	done()
	e.survives("new")
}

// 写入从头到尾都落在导出进行到一半时：归档里是不是新内容取决于读到哪了，所以不能删盘。
func TestReclaimWriteDuringExport(t *testing.T) {
	e := newReclaimEnv(t)
	e.save("old")
	e.o.wrapExport = func(rc io.ReadCloser) io.ReadCloser {
		return &onEOF{ReadCloser: rc, fn: func() {
			done := e.begin()
			e.save("new")
			done()
		}}
	}
	e.svc.reclaimNext(e.ctx)
	e.survives("new")
}

// onEOF 在读完最后一个字节、调用方看到结尾之前调用一次 fn。
type onEOF struct {
	io.ReadCloser
	fn func()
}

func (r *onEOF) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil && r.fn != nil {
		r.fn()
		r.fn = nil
	}
	return n, err
}

// 删盘提交那一刻到来的写入等提交完成，之后看到的是删除中的 orb（不会先报成功再丢）。
func TestReclaimWriteAtCommit(t *testing.T) {
	e := newReclaimEnv(t)
	state := make(chan string, 1)
	e.life.onDelete = func() {
		go func() {
			done, err := e.life.BeginWrite(e.ctx, srcOrb)
			if err != nil {
				state <- err.Error()
				return
			}
			defer done()
			o, err := e.st.Q.GetOrb(e.ctx, srcOrb)
			if err != nil {
				state <- err.Error()
				return
			}
			state <- o.State
		}()
		select {
		case s := <-state:
			t.Errorf("删盘提交之前写入就放行了，看到 %s", s)
			state <- s
		case <-time.After(50 * time.Millisecond):
		}
	}
	e.svc.reclaimNext(e.ctx)
	assert.Equal(t, orbs.StateDeleting, <-state)
}

// 一直不结束的写入只让这一轮不回收：回收立即返回，别的写入照常进入；写入方断开后下一轮照常回收。
func TestReclaimStuckWrite(t *testing.T) {
	e := newReclaimEnv(t)
	stuck := e.begin()
	e.svc.reclaimNext(e.ctx)
	e.kept(srcOrb)
	ctx, cancel := context.WithTimeout(e.ctx, time.Second)
	defer cancel()
	other, err := e.life.BeginWrite(ctx, srcOrb)
	require.NoError(t, err)
	other()

	stuck()
	e.exec(`UPDATE orbs SET state = 'stopped' WHERE id = ?`, srcOrb)
	e.svc.reclaimNext(e.ctx)
	assert.Equal(t, orbs.StateDeleting, e.orbState(srcOrb))
}
