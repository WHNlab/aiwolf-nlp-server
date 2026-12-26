package util

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// #21: ffprobe が固まり、子プロセスがパイプを握り続けても戻ること。
func TestGetDurationStopsHungCommand(t *testing.T) {
	dir := t.TempDir()
	probe := filepath.Join(dir, "ffprobe.sh")
	if err := os.WriteFile(probe, []byte("#!/bin/sh\nsleep 30 & sleep 30\n"), 0755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	started := time.Now()
	if _, err := GetDuration(ctx, probe, nil, probe); err == nil {
		t.Error("打ち切りがエラーになりません")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("打ち切りに時間がかかりすぎています: %s", elapsed)
	}
}
