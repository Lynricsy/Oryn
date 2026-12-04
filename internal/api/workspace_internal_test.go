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

// M39 S8：工作区保存与恢复的两个错误码经 threadErrStatus 映射为 409，响应体保留错误码与消息。
func TestWorkspaceErrorStatus(t *testing.T) {
	for _, code := range []string{"workspace_restoring", "workspace_saved"} {
		t.Run(code, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeThreadErr(rec, &threads.Error{Code: code, Message: "m"})
			assert.Equal(t, http.StatusConflict, rec.Code)
			var e apigen.Error
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e))
			assert.Equal(t, code, e.Code)
			assert.Equal(t, "m", e.Message)
		})
	}
}
