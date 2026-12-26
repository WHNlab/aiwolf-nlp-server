package rental

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestPreflightSharesOnlyProviderWideFailures(t *testing.T) {
	cases := []struct {
		name   string
		first  func() (*http.Response, error)
		shared bool
	}{
		{"接続断", func() (*http.Response, error) { return nil, errors.New("切断") }, false},
		{"タイムアウト", func() (*http.Response, error) { return nil, context.DeadlineExceeded }, false},
		{"形式不正", func() (*http.Response, error) { return apiResponse(200, "壊れた応答"), nil }, false},
		{"400", func() (*http.Response, error) { return apiResponse(400, `{}`), nil }, false},
		{"認証", func() (*http.Response, error) { return apiResponse(401, `{}`), nil }, true},
		{"利用枠", func() (*http.Response, error) {
			return apiResponse(429, `{"error":{"code":"insufficient_quota"}}`), nil
		}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var calls atomic.Int32
			w := newTestWorker(t, nil)
			w.mgr.client.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
				if calls.Add(1) == 1 {
					return c.first()
				}
				return apiResponse(200, speechResponse), nil
			})
			if w.mgr.preflight(context.Background(), "a") == nil {
				t.Fatal("1回目が成功しました")
			}
			err := w.mgr.preflight(context.Background(), "b")
			if c.shared && (err == nil || calls.Load() != 1) || !c.shared && (err != nil || calls.Load() != 2) {
				t.Fatalf("失敗の共有が不正です: err=%v calls=%d", err, calls.Load())
			}
		})
	}
}

func TestPreflightCancelDoesNotReachWaitingRoom(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{})
	w := newTestWorker(t, nil)
	w.mgr.client.http.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		return apiResponse(200, speechResponse), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	first, second := make(chan error), make(chan error)
	go func() { first <- w.mgr.preflight(ctx, "a") }()
	<-entered
	go func() { second <- w.mgr.preflight(context.Background(), "b") }()
	cancel()
	if <-first == nil {
		t.Fatal("中止した確認が成功しました")
	}
	if err := <-second; err != nil {
		t.Fatalf("他の部屋へ中止が波及しました: %v", err)
	}
}
