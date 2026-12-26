package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// 数据库的报错经任何一个出口都不把原文给用户：被占用是可重试的 503，磁盘满是 507，说不清的才是 500。
func TestInternalErrorsHideDatabaseText(t *testing.T) {
	exits := map[string]func(http.ResponseWriter, error){
		"orb":       writeOrbErr,
		"orb http":  func(w http.ResponseWriter, err error) { writeOrbHTTPErr(w, err, false) },
		"common":    func(w http.ResponseWriter, err error) { writeErr(w, httptest.NewRequest("GET", "/api/v1/x", nil), err) },
		"box":       func(w http.ResponseWriter, err error) { writeBoxErr(w, httptest.NewRequest("GET", "/api/v1/x", nil), err) },
		"stats":     writeStatsErr,
		"thread":    writeThreadErr,
		"file":      writeAttachErr,
		"share":     writeThreadShareErr,
		"viewFrame": writeViewFrameErr,
	}
	cases := []struct {
		name   string
		err    error
		status int
		code   string
		retry  bool
	}{
		{"busy", busyErr(t), http.StatusServiceUnavailable, "temporarily_unavailable", true},
		{"full", fullErr(t), http.StatusInsufficientStorage, "server_disk_full", false},
		{"other", errors.New("sql: database schema is broken"), http.StatusInternalServerError, "internal", false},
	}
	for name, exit := range exits {
		for _, c := range cases {
			t.Run(name+"/"+c.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				exit(rec, fmt.Errorf("创建 orb: %w", c.err))
				require.Equal(t, c.status, rec.Code)
				require.Equal(t, c.retry, rec.Header().Get("Retry-After") != "")
				var body struct{ Code, Message string }
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				require.Equal(t, c.code, body.Code)
				require.NotContains(t, body.Message, "database")
				require.NotContains(t, body.Message, "SQLITE")
			})
		}
	}
}

// busyErr 是真实的 SQLITE_BUSY。
func busyErr(t *testing.T) error {
	t.Helper()
	st := storetest.Open(t, context.Background(), t.TempDir())
	reads := storetest.WatchReads(st)
	reads.Busy(t)
	reads.Reset(0)
	_, err := st.Q.GetOrb(context.Background(), "orb_x")
	require.ErrorContains(t, err, "SQLITE_BUSY")
	return err
}

// fullErr 是真实的 SQLITE_FULL：把库的页数上限压到当前大小再写。
func fullErr(t *testing.T) error {
	t.Helper()
	d, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "full.db"))
	require.NoError(t, err)
	defer func() { _ = d.Close() }()
	d.SetMaxOpenConns(1)
	_, err = d.Exec("CREATE TABLE x (y); PRAGMA max_page_count = 2; INSERT INTO x VALUES (zeroblob(100000))")
	require.ErrorContains(t, err, "full")
	return err
}
