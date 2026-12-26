package rental

import (
	"net/http"
	"testing"
)

func failingWorker(t *testing.T, status int) (*worker, func() string, *int) {
	t.Helper()
	calls := 0
	w := newTestWorker(t, nil)
	w.mgr.client.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return apiResponse(status, `{}`), nil
	})
	return w, captureResponses(t, w), &calls
}

func TestOnlyProviderWideFailuresDegradeImmediately(t *testing.T) {
	for status, want := range map[int]bool{400: false, 408: false, 409: false, 404: false, 401: true, 403: true} {
		w, next, _ := failingWorker(t, status)
		w.handle(packet("TALK"))
		next()
		if w.degraded != want {
			t.Errorf("status=%d degraded=%v", status, w.degraded)
		}
	}
	for status, want := range map[int]bool{400: false, 408: true, 409: true, 429: true, 500: true} {
		if got := classifyAPIError(status, nil).retryable(); got != want {
			t.Errorf("status=%d retryable=%v", status, got)
		}
	}
	for _, code := range []string{"insufficient_quota", "model_not_found"} {
		if !classifyAPIError(404, []byte(`{"error":{"code":"`+code+`"}}`)).permanent() {
			t.Errorf("%sが恒久障害ではありません", code)
		}
	}
}
