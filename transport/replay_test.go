package transport

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
)

func TestHistoryFailureReturns503AndRetrySucceeds(t *testing.T) {
	cfg := testConfig(t, true, false)
	dir := os.Getenv("AIWOLF_REPLAY_DIR")
	require.NoError(t, os.MkdirAll(dir, 0700))
	id := ulid.Make().String()
	path := filepath.Join(dir, id+".json")
	record, err := json.Marshal(object{"version": 1, "id": id, "status": "finished", "finished_at": time.Now(), "seq": 1, "events": []object{{"seq": 1, "type": "talk", "text": "テスト"}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, record, 0600))
	s, err := NewServer(cfg)
	require.NoError(t, err)
	web := s.buildWebRouter()
	defer s.agents.Close()
	get := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		web.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/rooms/"+id+"/history?cursor=0", nil))
		return rec
	}
	require.NoError(t, os.Remove(path))
	offline := get()
	require.Equal(t, 503, offline.Code)
	require.NotContains(t, offline.Body.String(), dir)
	require.Contains(t, offline.Header().Get("Cache-Control"), "no-store")
	require.NoError(t, os.WriteFile(path, record, 0600))
	retry := get()
	require.Equal(t, 200, retry.Code)
	require.Contains(t, retry.Body.String(), "テスト")
}
