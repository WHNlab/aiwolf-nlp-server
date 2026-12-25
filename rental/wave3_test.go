package rental

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCachedProviderErrorDoesNotExtendOutage(t *testing.T) {
	w := newTestWorker(t, nil)
	until := time.Now().Add(10 * time.Second)
	w.mgr.checkErr = &APIError{Kind: "quota"}
	w.mgr.checkUntil = until
	w.handle(packet("TALK"))
	if !w.mgr.checkUntil.Equal(until) {
		t.Fatalf("停止期限が延びました: %v", w.mgr.checkUntil.Sub(until))
	}
}

func TestMatchCapSettings(t *testing.T) {
	t.Setenv("AIWOLF_RENTAL_DAILY_USD", "5")
	for raw, want := range map[string]float64{"": 1, "0": 0, "abc": 0, "-1": 0, "0.001": 0, "0.5": 0.5, "9": 5} {
		t.Setenv("AIWOLF_RENTAL_MATCH_USD", raw)
		b := NewBudgetInMemory()
		if got := b.MatchCap(); got != want {
			t.Errorf("%qの試合上限が不正です: %v", raw, got)
		}
		if (b.StopReason() != "") != (want == 0) {
			t.Errorf("%qの受付状態が不正です: %q", raw, b.StopReason())
		}
	}
}

func TestMatchUsageSurvivesDayChange(t *testing.T) {
	dir := budgetEnv(t)
	b := NewBudget(dir)
	if _, err := b.Reserve("room", 0.8); err != nil {
		t.Fatal(err)
	}
	b.day = "2000-01-01"
	b.matchDay["room"] = b.day
	if _, err := b.Reserve("room", 0.8); err == nil {
		t.Fatal("日付をまたいで試合上限がリセットされました")
	}
	if _, err := b.Reserve("other", 0.8); err != nil {
		t.Fatalf("日次の利用量がリセットされていません: %v", err)
	}
	b.EndMatch("room")
	if _, ok := NewBudget(dir).matches["room"]; ok {
		t.Fatal("終了した試合の利用量が残っています")
	}
}

func TestBudgetDayIsJapanTime(t *testing.T) {
	if got := dayOf(time.Date(2026, 1, 1, 15, 0, 0, 0, time.UTC)); got != "2026-01-02" {
		t.Fatalf("日付の基準が不正です: %s", got)
	}
}

func TestFallbackTargetExcludesSelf(t *testing.T) {
	w := newTestWorker(t, nil)
	w.info.Agent = json.RawMessage(`"自分"`)
	for range 100 {
		if got := w.pickFallback([]string{"自分", "相手"}); got != "相手" {
			t.Fatalf("自分を選びました: %s", got)
		}
	}
	if got := w.pickFallback([]string{"自分"}); got != "自分" {
		t.Fatalf("候補がありません: %s", got)
	}
}

func TestWorkerPanicIsRecovered(t *testing.T) {
	w := newTestWorker(t, func(string) string { panic("テスト用のpanic") })
	var state string
	w.onState = func(s, _ string) { state = s }
	w.mgr.workers[w.seat] = w
	w.run()
	if state != "failed" || len(w.mgr.workers) != 0 {
		t.Fatalf("panic後の状態が不正です: state=%q workers=%d", state, len(w.mgr.workers))
	}
	if w.mgr.checking != nil {
		t.Fatal("接続確認が解放されていません")
	}
}
