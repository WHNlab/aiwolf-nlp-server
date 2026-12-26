package transport

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

// #80
func TestSegmentCleanupFinishesBeforeListening(t *testing.T) {
	cfg, err := model.LoadFromPath("../test/config/room.yml")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Matching.IsOptimize = false
	cfg.TTSBroadcaster.Enable = true
	cfg.TTSBroadcaster.SegmentDir = t.TempDir()
	stale := filepath.Join(cfg.TTSBroadcaster.SegmentDir, "stale.ts")
	if err := os.WriteFile(stale, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewServer(*cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("前回のセグメントが残っています: %v", err)
	}
}

// #81
func TestRealtimeInitFailureStopsStartup(t *testing.T) {
	cfg, err := model.LoadFromPath("../test/config/room.yml")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0644); err != nil {
		t.Fatal(err)
	}
	cfg.Matching.IsOptimize = false
	cfg.RealtimeBroadcaster.Enable = true
	cfg.RealtimeBroadcaster.OutputDir = filepath.Join(file, "sub")
	if _, err := NewServer(*cfg); err == nil {
		t.Error("起動に成功しています")
	}
}
