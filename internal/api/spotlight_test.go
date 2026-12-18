package api

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestSpotlightLogRef(t *testing.T) {
	row := db.ListEntriesRangeRow{Type: "message", File: "main/child.jsonl", Payload: []byte(`{"message":{"role":"toolResult","details":{"spotlight":{"original":{"url":"local://1.log","shapedUrl":"local://12.log"}}}}}`)}
	session, file := spotlightLogRef(row, apigen.Shaped)
	assert.Equal(t, "main", session)
	assert.Equal(t, "12.log", file)
	row.File = "other.jsonl"
	session, file = spotlightLogRef(row, apigen.Original)
	assert.Equal(t, "other", session)
	assert.Equal(t, "1.log", file)
	row.Payload = []byte(`{"message":{"role":"toolResult","details":{"spotlight":{"original":{"url":"local://../1.log"}}}}}`)
	_, file = spotlightLogRef(row, apigen.Original)
	assert.Empty(t, file)
}
