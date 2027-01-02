package search

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 同样的请求只读一遍，走一个不影响别人，都走了才停；停下之后再来的重新读。
func TestOutlineSharesOneScan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var scans, stopped atomic.Int32
		release := make(chan struct{})
		o := newOutlines(nil)
		o.read = func(ctx context.Context, _ string, _ *string) (apigen.ThreadOutline, error) {
			scans.Add(1)
			select {
			case <-release:
				return apigen.ThreadOutline{Turns: make([]apigen.ThreadOutlineTurn, 3)}, nil
			case <-ctx.Done():
				stopped.Add(1)
				return apigen.ThreadOutline{}, ctx.Err()
			}
		}
		key := outlineKey{"T", 9, "leaf"}
		var wg sync.WaitGroup
		ask := func(key outlineKey) (leave context.CancelFunc, got *error) {
			ctx, cancel := context.WithCancel(t.Context())
			got = new(error)
			wg.Go(func() {
				res, err := o.get(ctx, key, nil)
				if *got = err; err == nil {
					assert.Len(t, res.Turns, 3)
				}
			})
			synctest.Wait()
			return cancel, got
		}

		leaveA, errA := ask(key)
		leaveB, errB := ask(key)
		assert.EqualValues(t, 1, scans.Load())
		leaveA()
		synctest.Wait()
		require.ErrorIs(t, *errA, context.Canceled)
		assert.Zero(t, stopped.Load(), "还有人在等")
		leaveB()
		synctest.Wait()
		require.ErrorIs(t, *errB, context.Canceled)
		assert.EqualValues(t, 1, stopped.Load())

		leaveC, errC := ask(key)
		defer leaveC()
		leaveD, errD := ask(outlineKey{"T", 10, "leaf2"}) // 又写了一条：不能等旧的那一遍
		defer leaveD()
		assert.EqualValues(t, 3, scans.Load())
		close(release)
		wg.Wait()
		require.NoError(t, *errC)
		require.NoError(t, *errD)
		assert.Empty(t, o.runs)
	})
}

// 没读完、读的时候崩了，都只是这一次失败。
func TestOutlineScanFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := newOutlines(nil)
		o.read = func(ctx context.Context, _ string, _ *string) (apigen.ThreadOutline, error) {
			<-ctx.Done()
			return apigen.ThreadOutline{}, ctx.Err()
		}
		begin := time.Now()
		_, err := o.get(t.Context(), outlineKey{thread: "T"}, nil)
		require.ErrorIs(t, err, ErrOutlineTimeout)
		assert.Equal(t, 20*time.Second, time.Since(begin))

		o.read = func(context.Context, string, *string) (apigen.ThreadOutline, error) { panic("bad row") }
		_, err = o.get(t.Context(), outlineKey{thread: "T"}, nil)
		require.ErrorContains(t, err, "bad row")
		assert.False(t, errors.Is(err, ErrOutlineTimeout))
		assert.Empty(t, o.runs)
	})
}
