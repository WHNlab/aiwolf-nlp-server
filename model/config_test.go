package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundledConfigsAreValid(t *testing.T) {
	var paths []string
	for _, pattern := range []string{"../config/*.yml", "../test/config/*.yml"} {
		found, err := filepath.Glob(pattern)
		if err != nil || len(found) == 0 {
			t.Fatalf("設定ファイルが見つかりません: %s %v", pattern, err)
		}
		paths = append(paths, found...)
	}
	for _, path := range paths {
		config, err := LoadFromPath(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		if _, err := NewSetting(*config); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestLoadFromPathRejectsInvalidConfig(t *testing.T) {
	base, err := os.ReadFile("../config/default_5.yml")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"役職の合計が不一致":    {"      VILLAGER: 2\n", "      VILLAGER: 1\n", "一致しません"},
		"投票回数が0":       {"  vote:\n    max_count: 1", "  vote:\n    max_count: 0", "game.vote.max_count"},
		"タイムアウトの書き忘れ":  {"    action: 60s\n", "", "server.timeout.action"},
		"未知のアクション":     {`actions: ["talk"]`, `actions: ["tolk"]`, "不明なアクション"},
		"キーの綴り間違い":     {"  max_day: -1\n", "  max_days: -1\n", "max_days"},
		"文字数制限が-1未満":   {"mention_length: 50", "mention_length: -2", "max_length"},
		"エラー割合が範囲外":    {"max_continue_error_ratio: 0.2", "max_continue_error_ratio: 1.5", "max_continue_error_ratio"},
		"文字数制限内の綴り間違い": {"      per_talk: -1\n", "      per_tlak: -1\n", "per_tlak"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(string(base), c.old) {
				t.Fatalf("置換対象がありません: %q", c.old)
			}
			path := filepath.Join(t.TempDir(), "c.yml")
			if err := os.WriteFile(path, []byte(strings.Replace(string(base), c.old, c.new, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadFromPath(path); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%q を含むエラーになりません: %v", c.want, err)
			}
		})
	}
}

func TestOmittedWhisperBlockIsUnlimited(t *testing.T) {
	data, err := os.ReadFile("../config/default_5.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	start, end := strings.Index(s, "  whisper:\n"), strings.Index(s, "  vote:\n")
	path := filepath.Join(t.TempDir(), "c.yml")
	if err := os.WriteFile(path, []byte(s[:start]+s[end:]), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := LoadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.Game.Whisper.MaxLength.PerTalk != -1 {
		t.Fatalf("省略した whisper が無制限になりません: %d", config.Game.Whisper.MaxLength.PerTalk)
	}
}

func TestValidateRejectsDuplicateProfileName(t *testing.T) {
	config, err := LoadFromPath("../config/default_5.yml")
	if err != nil {
		t.Fatal(err)
	}
	config.CustomProfile.Enable = true
	config.CustomProfile.Profiles = []Profile{{Name: "A"}, {Name: "B"}, {Name: "C"}, {Name: "D"}, {Name: "A"}}
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "重複") {
		t.Fatalf("重複が拒否されません: %v", err)
	}
}

func TestOmittedAndDisabledMaxLength(t *testing.T) {
	config, err := LoadFromPath("../config/default_5.yml")
	if err != nil {
		t.Fatal(err)
	}
	config.Game.Talk.MaxLength.MentionLength = -1
	setting, err := NewSetting(*config)
	if err != nil {
		t.Fatal(err)
	}
	if setting.Talk.MaxLength.MentionLength != nil {
		t.Fatal("mention_length: -1 が無効になりません")
	}

	data, err := os.ReadFile("../config/default_5.yml")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "c.yml")
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), "      per_talk: -1\n", "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	omitted, err := LoadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if omitted.Game.Talk.MaxLength.PerTalk != -1 {
		t.Fatalf("省略した per_talk が無制限になりません: %d", omitted.Game.Talk.MaxLength.PerTalk)
	}
}
