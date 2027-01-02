package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 工作区保存与恢复冲突：网页与对外接口都保留业务错误码和说明。
func TestWorkspaceErrorStatus(t *testing.T) {
	for _, code := range []string{"workspace_restoring", "workspace_saved", "workspace_archive_corrupt"} {
		t.Run(code, func(t *testing.T) {
			rec := httptest.NewRecorder()
			err := &threads.Error{Code: code, Message: "m"}
			writeThreadErr(rec, err)
			assert.Equal(t, http.StatusConflict, rec.Code)
			var e apigen.Error
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e))
			assert.Equal(t, code, e.Code)
			assert.Equal(t, "m", e.Message)
			status, got, msg := externalErr(err)
			assert.Equal(t, http.StatusConflict, status)
			assert.Equal(t, code, got)
			assert.Equal(t, "m", msg)
		})
	}
}
