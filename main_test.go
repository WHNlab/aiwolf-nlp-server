package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

func TestReductionModeDoesNotNeedDefaultConfig(t *testing.T) {
	if args := os.Getenv("AIWOLF_TEST_MAIN_CONFIG"); args != "" {
		os.Args = []string{"server", "-r", "-c", "missing.yml", "-s", args, "-d", args}
		main()
		return
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "match.yml")
	// 設定の検証が厳しくなっても通るよう、配布設定の出力先だけを差し替える。
	data, err := os.ReadFile("config/default_5.yml")
	if err != nil {
		t.Fatal(err)
	}
	config := regexp.MustCompile(`(?m)^  output_path: .*$`).ReplaceAllString(string(data), "  output_path: "+filepath.Join(dir, "history.json"))
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestReductionModeDoesNotNeedDefaultConfig$")
	cmd.Env = append(os.Environ(), "AIWOLF_TEST_MAIN_CONFIG="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("縮約モードが失敗しました: %v\n%s", err, out)
	}
}

func TestUnknownConfigKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "typo.yml")
	if err := os.WriteFile(path, []byte("server:\n  web_sokcet: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if checkUnknownKeys(path) == nil {
		t.Fatal("キーの誤記を検出できません")
	}
	paths, _ := filepath.Glob("config/*.yml")
	for _, p := range paths {
		if err := checkUnknownKeys(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}
