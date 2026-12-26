package room

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

// Webは人数だけを差し替えるため、人狼が複数の人数を選べる設定には囁き回数が必要。
func TestDistributedConfigsAllowWhisperForMultipleWerewolves(t *testing.T) {
	paths, err := filepath.Glob("../config/*.yml")
	if err != nil || len(paths) == 0 {
		t.Fatal("設定ファイルがありません", err)
	}
	for _, path := range paths {
		cfg, err := model.LoadFromPath(path)
		if err != nil {
			t.Fatal(err)
		}
		for count, roles := range cfg.Logic.Roles {
			if roles["WEREWOLF"] < 2 {
				continue
			}
			whisper := cfg.Game.Whisper.MaxCount
			if whisper.PerAgent <= 0 || whisper.PerDay <= 0 {
				t.Errorf("%s: %d人村で囁けません per_agent=%d per_day=%d", path, count, whisper.PerAgent, whisper.PerDay)
			}
		}
	}
}

func TestPublicWSURLDefaultsToEmpty(t *testing.T) {
	compose, err := os.ReadFile("../docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(compose), `PUBLIC_WS_URL: "${PUBLIC_WS_URL-}"`) {
		t.Error("Composeの公開WS URLの既定が空ではありません")
	}
	env, err := os.ReadFile("../config/example.env")
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`(?m)^\s*PUBLIC_WS_URL=\S`).Match(env) {
		t.Error("example.envが公開WS URLを設定しています")
	}
}

// VOICEVOXとffmpegが無い既定の環境でエラーを出さないため、配布設定のTTSは無効にする。
func TestDistributedConfigsDisableTTS(t *testing.T) {
	paths, err := filepath.Glob("../config/*.yml")
	if err != nil || len(paths) == 0 {
		t.Fatal("設定ファイルがありません", err)
	}
	for _, path := range paths {
		cfg, err := model.LoadFromPath(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.TTSBroadcaster.Enable {
			t.Errorf("%s: TTSが有効です", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "github.com/aiwolfdial/aiwolf-nlp-server/blob/") {
			t.Errorf("%s: 文書リンクが派生元を指しています", path)
		}
	}
}

func TestDockerImageListensOutsideAndStoresInData(t *testing.T) {
	data, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"HOST=0.0.0.0", "WEB_HOST=0.0.0.0", "AIWOLF_DATA_DIR=/data ", "AIWOLF_REPLAY_DIR=/data/room-replays"} {
		if !regexp.MustCompile(`(?m)^(ENV|\s)\s*` + regexp.QuoteMeta(strings.TrimSpace(v)) + `(\s|$)`).Match(data) {
			t.Errorf("Dockerfileに %s がありません", v)
		}
	}
}

func TestSevenPlayerSettings(t *testing.T) {
	paths, err := filepath.Glob("../config/*.yml")
	if err != nil || len(paths) == 0 {
		t.Fatal(err)
	}
	for _, path := range paths {
		cfg, err := model.LoadFromPath(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Game.AgentCount = 7
		want := map[string]int{"WEREWOLF": 2, "POSSESSED": 0, "SEER": 1, "BODYGUARD": 1, "VILLAGER": 3, "MEDIUM": 0}
		if !maps.Equal(cfg.Logic.Roles[7], want) || cfg.CustomProfile.Enable && len(cfg.CustomProfile.Profiles) < 7 {
			t.Fatal(path)
		}
		if _, err := model.NewSetting(*cfg); err != nil {
			t.Fatal(path, err)
		}
	}
}
