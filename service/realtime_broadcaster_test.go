package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

func newTestRealtime(t *testing.T, delay time.Duration) *RealtimeBroadcaster {
	t.Helper()
	var config model.Config
	config.RealtimeBroadcaster = model.RealtimeBroadcasterConfig{OutputDir: t.TempDir(), Filename: "{game_id}", Delay: delay}
	rb, err := NewRealtimeBroadcaster(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rb.Close)
	return rb
}

func readOutput(t *testing.T, rb *RealtimeBroadcaster, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(rb.config.OutputDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// #46
func TestRealtimeListDropsFinishedGame(t *testing.T) {
	rb := newTestRealtime(t, 0)
	rb.TrackStartGame("g", nil)
	rb.Emit("g", model.GameState{}, "開始", nil, nil, nil, nil)
	if err := rb.TrackEndGame("g"); err != nil {
		t.Fatal(err)
	}
	if got := readOutput(t, rb, "games.json"); got != "[]" {
		t.Errorf("終了したゲームが残っています: %s", got)
	}
}

// #48
func TestRealtimeDelayHoldsPacketsUntilClose(t *testing.T) {
	rb := newTestRealtime(t, time.Hour)
	rb.TrackStartGame("g", nil)
	for _, event := range []string{"first", "second", "third"} {
		rb.Emit("g", model.GameState{}, event, nil, nil, nil, nil)
	}
	if err := rb.TrackEndGame("g"); err != nil {
		t.Fatal(err)
	}
	if got := readOutput(t, rb, "g.jsonl"); got != "" {
		t.Errorf("遅延せずに書き出しています: %s", got)
	}

	rb.Close()
	lines := strings.Split(readOutput(t, rb, "g.jsonl"), "\n")
	if len(lines) != 3 {
		t.Fatalf("行数が不正です: %q", lines)
	}
	for i, event := range []string{"first", "second", "third"} {
		if !strings.Contains(lines[i], `"event":"`+event+`"`) {
			t.Errorf("順序が不正です: %q", lines)
		}
	}
	if got := readOutput(t, rb, "games.json"); got != "[]" {
		t.Errorf("終了したゲームが残っています: %s", got)
	}
}

// #48
func TestRealtimeDelayedPacketsAreWritten(t *testing.T) {
	rb := newTestRealtime(t, 10*time.Millisecond)
	rb.TrackStartGame("g", nil)
	value, _ := rb.data.Load("g")
	rb.Emit("g", model.GameState{}, "開始", nil, nil, nil, nil)
	rb.TrackEndGame("g")
	select {
	case <-value.(*RealtimeBroadcasterLog).done:
	case <-time.After(30 * time.Second):
		t.Fatal("ワーカーが終了しません")
	}
	if got := readOutput(t, rb, "g.jsonl"); !strings.Contains(got, `"event":"開始"`) {
		t.Errorf("遅延したパケットがありません: %s", got)
	}
}

// #81
func TestRealtimeInitFailureIsReturned(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0644); err != nil {
		t.Fatal(err)
	}
	var config model.Config
	config.RealtimeBroadcaster.OutputDir = filepath.Join(file, "sub")
	if _, err := NewRealtimeBroadcaster(config); err == nil {
		t.Error("初期化の失敗が返りません")
	}
}

// #47
func TestGameLogIsAppended(t *testing.T) {
	var config model.Config
	config.GameLogger = model.GameLoggerConfig{OutputDir: t.TempDir(), Filename: "{game_id}"}
	logger := NewGameLogger(config)
	logger.TrackStartGame("g", nil)
	path := filepath.Join(config.GameLogger.OutputDir, "g.log")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"one", "two"} {
		if err := logger.AppendLog("g", line); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// 全体を置き換えるとファイルの実体が変わる。
	if !os.SameFile(before, after) {
		t.Error("追記ではなく書き直しています")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "one\ntwo" {
		t.Errorf("内容が不正です: %q %v", data, err)
	}
}
