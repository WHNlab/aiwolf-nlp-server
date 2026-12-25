package rental

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func budgetEnv(t *testing.T) string {
	t.Helper()
	t.Setenv("AIWOLF_RENTAL_DAILY_USD", "1")
	t.Setenv("AIWOLF_RENTAL_MATCH_USD", "1")
	return t.TempDir()
}

func TestSaveFailureRecoversWithoutLosingCost(t *testing.T) {
	dir := budgetEnv(t)
	b := NewBudget(dir)
	settle, err := b.Reserve("room", 0.1)
	if err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	good := b.path
	b.path = filepath.Join(blocker, "rental-usage.json")
	settle(usage{}) // 保存に失敗する
	if _, err := b.Reserve("room", 0.1); !errors.Is(err, errStorage) {
		t.Fatalf("保存できないまま予約しました: %v", err)
	}
	if reason := b.StopReason(); !strings.Contains(reason, "記録できない") {
		t.Fatalf("停止理由が不正です: %q", reason)
	}
	b.path = good
	if reason := b.StopReason(); reason != "" {
		t.Fatalf("復旧後も停止しています: %q", reason)
	}
	if got := NewBudget(dir).spent; got != 0.1 {
		t.Fatalf("利用額が失われました: %v", got)
	}
}

func TestReadFailureKeepsSavedUsage(t *testing.T) {
	dir := budgetEnv(t)
	path := filepath.Join(dir, "rental-usage.json")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	b := NewBudget(dir)
	if b.StopReason() == "" {
		t.Fatal("読めないのに受け付けました")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	saved := `{"day":"` + today() + `","spent_usd":0.5}`
	if err := os.WriteFile(path, []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	if reason := b.StopReason(); reason != "" || b.spent != 0.5 {
		t.Fatalf("復旧できません: %q spent=%v", reason, b.spent)
	}
}

func TestCorruptUsageIsQuarantinedAndBlocksToday(t *testing.T) {
	dir := budgetEnv(t)
	path := filepath.Join(dir, "rental-usage.json")
	if err := os.WriteFile(path, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	b := NewBudget(dir)
	backups, _ := filepath.Glob(path + ".corrupt-*")
	if len(backups) != 1 {
		t.Fatalf("退避されていません: %v", backups)
	}
	if data, _ := os.ReadFile(backups[0]); string(data) != "{broken" {
		t.Fatalf("退避内容が不正です: %q", data)
	}
	for _, got := range []*Budget{b, NewBudget(dir)} {
		if !strings.Contains(got.StopReason(), "破損") {
			t.Fatalf("再開してしまいました: %q", got.StopReason())
		}
		if _, err := got.Reserve("room", 0.1); !errors.Is(err, errStorage) {
			t.Fatalf("予約できました: %v", err)
		}
	}
	b.day = "2000-01-01"
	if reason := b.StopReason(); reason != "" {
		t.Fatalf("翌日も停止しています: %q", reason)
	}
}
