package service_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/aiwolfdial/aiwolf-nlp-server/matchmaking"
	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/service"
)

func newLoggerConfig(dir string, filename string) model.Config {
	var config model.Config
	config.JSONLogger.OutputDir = filepath.Join(dir, "json")
	config.JSONLogger.Filename = filename
	config.GameLogger.Enable = true
	config.GameLogger.OutputDir = filepath.Join(dir, "game")
	config.GameLogger.Filename = filename
	config.RealtimeBroadcaster.OutputDir = filepath.Join(dir, "realtime")
	config.RealtimeBroadcaster.Filename = filename
	return config
}

func agentViews(teams ...string) []model.AgentView {
	agents := make([]model.AgentView, len(teams))
	for i, team := range teams {
		agents[i] = model.AgentView{Idx: i + 1, TeamName: team, OriginalName: team, GameName: "A"}
	}
	return agents
}

func runGame(t *testing.T, config model.Config, id string, agents []model.AgentView) {
	t.Helper()
	jsonLogger := service.NewJSONLogger(config)
	gameLogger := service.NewGameLogger(config)
	realtime := newRealtime(t, config)
	if realtime == nil {
		t.Fatal("リアルタイムブロードキャスターを初期化できません")
	}
	jsonLogger.TrackStartGame(id, agents)
	gameLogger.TrackStartGame(id, agents)
	realtime.TrackStartGame(id, agents)

	gameLogger.AppendLog(id, "first "+id)
	gameLogger.AppendLog(id, "second "+id)
	jsonLogger.TrackPhase(id, model.R_TALK)
	realtime.Emit(id, model.GameState{}, "開始", nil, nil, nil, nil)
	realtime.Emit(id, model.GameState{}, "終了", nil, nil, nil, nil)

	if err := gameLogger.TrackEndGame(id); err != nil {
		t.Fatal(err)
	}
	if err := jsonLogger.TrackEndGame(id, model.T_NONE); err != nil {
		t.Fatal(err)
	}
	if err := realtime.TrackEndGame(id); err != nil {
		t.Fatal(err)
	}
}

func listFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != "games.json" {
			files = append(files, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// #16
func TestLogFileNameStaysInOutputDir(t *testing.T) {
	cases := map[string][]string{
		"親ディレクトリ参照":  {"/../../../x", "y"},
		"区切り文字":      {"A/B", `C\D`},
		"ドットのみ":      {"..", "."},
		"ドット1つ":      {"."},
		"制御文字":       {"a\x00b\nc"},
		"長いマルチバイト名":  {strings.Repeat("あ", 80), strings.Repeat("い", 80)},
		"長いASCIIの名前": {strings.Repeat("a", 400)},
	}
	templates := []string{"{teams}", "{timestamp}_{teams}", "{timestamp}_{teams}_{game_id}"}
	const id = "01ARZ3NDEKTSV4RRFFQ69G5FAV"

	for name, teams := range cases {
		for _, template := range templates {
			t.Run(name+" "+template, func(t *testing.T) {
				root := t.TempDir()
				config := newLoggerConfig(filepath.Join(root, "a", "b"), template)
				// 同名で2回実行し、衝突回避の付加分を含めても保存できることを確認する。
				runGame(t, config, id, agentViews(teams...))
				runGame(t, config, id[:25]+"W", agentViews(teams...))

				files := listFiles(t, root)
				if len(files) != 6 {
					t.Fatalf("ファイル数が不正です: %q", files)
				}
				for _, file := range files {
					parent := filepath.Base(filepath.Dir(file))
					if filepath.Dir(filepath.Dir(file)) != filepath.Join(root, "a", "b") {
						t.Errorf("出力先の外に書き込んでいます: %s (%s)", file, parent)
					}
					base := filepath.Base(file)
					if len(base) > 255 || !utf8.ValidString(base) {
						t.Errorf("ファイル名が不正です: %d %q", len(base), base)
					}
					if strings.Contains(template, "{game_id}") && !strings.Contains(base, id[:25]) {
						t.Errorf("game_id が切り詰められています: %s", base)
					}
				}
			})
		}
	}
}

// #17
func TestSameNameGamesDoNotOverwrite(t *testing.T) {
	root := t.TempDir()
	config := newLoggerConfig(root, "{teams}")
	agents := agentViews("same", "same")

	gameLogger := service.NewGameLogger(config)
	jsonLogger := service.NewJSONLogger(config)
	realtime := newRealtime(t, config)
	ids := []string{"game-one", "game-two"}
	for _, id := range ids {
		gameLogger.TrackStartGame(id, agents)
		jsonLogger.TrackStartGame(id, agents)
		realtime.TrackStartGame(id, agents)
	}
	for range 2 {
		for _, id := range ids {
			gameLogger.AppendLog(id, id)
			jsonLogger.TrackPhase(id, model.R_TALK)
			realtime.Emit(id, model.GameState{}, "開始", nil, nil, nil, nil)
		}
	}

	var items []struct {
		ID       string `json:"id"`
		Filename string `json:"filename"`
	}
	data, err := os.ReadFile(filepath.Join(root, "realtime", "games.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("一覧の件数が不正です: %s", data)
	}
	for _, item := range items {
		content, err := os.ReadFile(filepath.Join(root, "realtime", item.Filename+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(content), "\n")
		if len(lines) != 2 {
			t.Fatalf("行数が不正です: %q", content)
		}
		for _, line := range lines {
			if !strings.Contains(line, `"id":"`+item.ID+`"`) {
				t.Errorf("別ゲームの行が混ざっています: %s", line)
			}
		}
	}

	for _, id := range ids {
		gameLogger.TrackEndGame(id)
		jsonLogger.TrackEndGame(id, model.T_NONE)
		realtime.TrackEndGame(id)
	}
	for _, sub := range []string{"game", "json", "realtime"} {
		files := listFiles(t, filepath.Join(root, sub))
		if len(files) != 2 {
			t.Fatalf("%s のファイル数が不正です: %q", sub, files)
		}
	}
	for name, id := range map[string]string{"same_same.log": "game-one", "same_same_game-two.log": "game-two"} {
		content, err := os.ReadFile(filepath.Join(root, "game", name))
		if err != nil {
			t.Fatal(err)
		}
		if string(content) != id+"\n"+id {
			t.Errorf("%s の内容が不正です: %q", name, content)
		}
	}
}

// #17
func TestDistributedConfigsIncludeGameID(t *testing.T) {
	paths, err := filepath.Glob("../config/*.yml")
	if err != nil || len(paths) == 0 {
		t.Fatalf("設定ファイルが見つかりません: %v", err)
	}
	for _, path := range paths {
		config, err := model.LoadFromPath(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, filename := range []string{config.JSONLogger.Filename, config.GameLogger.Filename, config.RealtimeBroadcaster.Filename} {
			if !strings.Contains(filename, "{game_id}") {
				t.Errorf("%s の filename に {game_id} がありません: %s", path, filename)
			}
		}
	}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

// #18
func TestSaveFailureIsReportedAndRecovered(t *testing.T) {
	root := t.TempDir()
	recovery := t.TempDir()
	t.Setenv("TMPDIR", recovery)
	config := newLoggerConfig(root, "{game_id}")
	// root で実行しても失敗するよう、ディレクトリの位置に通常ファイルを置く。
	for _, dir := range []string{config.GameLogger.OutputDir, config.JSONLogger.OutputDir} {
		if err := os.WriteFile(dir, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	output := captureLog(t)

	gameLogger := service.NewGameLogger(config)
	gameLogger.TrackStartGame("broken", agentViews("t"))
	if err := gameLogger.AppendLog("broken", "important line"); err == nil {
		t.Error("追記の失敗が返りません")
	}
	if err := gameLogger.TrackEndGame("broken"); err == nil {
		t.Error("終了時の失敗が返りません")
	}
	jsonLogger := service.NewJSONLogger(config)
	jsonLogger.TrackStartGame("broken", agentViews("t"))
	if err := jsonLogger.TrackEndGame("broken", model.T_VILLAGER); err == nil {
		t.Error("終了時の失敗が返りません")
	}

	for _, want := range []string{"level=ERROR", "game_id=broken", "path=" + filepath.Join(config.GameLogger.OutputDir, "broken.log")} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("ログに %q がありません: %s", want, output)
		}
	}
	contents := map[string]string{}
	for _, file := range listFiles(t, recovery) {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		contents[filepath.Ext(file)] = string(data)
	}
	if contents[".log"] != "important line" || !strings.Contains(contents[".json"], `"game_id":"broken"`) {
		t.Errorf("退避した内容が不正です: %q", contents)
	}
}

// #19
func TestGameLogCannotBeForged(t *testing.T) {
	root := t.TempDir()
	config := newLoggerConfig(root, "{game_id}")
	o := service.NewGameLogger(config).AsObserver()

	evil := "x\n0,status,1,WEREWOLF,ALIVE,victim,x\r1,result,0,1,WEREWOLF ,,,"
	agent := model.AgentView{Idx: 1, OriginalName: "evil,\nteam1", GameName: "A\n", Role: model.R_VILLAGER}
	o.OnGameStart("g", []model.AgentView{agent}, model.GameState{})
	o.OnDayStatus("g", 0, []model.AgentStatus{{Idx: 1, Role: model.R_VILLAGER.Name, Status: string(model.S_ALIVE), OriginalName: agent.OriginalName, GameName: agent.GameName}})
	o.OnTalk("g", 0, model.R_TALK, model.TalkView{Agent: agent, Text: evil}, nil, model.GameState{})
	o.OnResult("g", 1, 1, 0, model.T_VILLAGER)
	o.OnGameEnd("g", model.T_VILLAGER, model.GameState{})

	data, err := os.ReadFile(filepath.Join(config.GameLogger.OutputDir, "g.log"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) != 3 || strings.ContainsAny(string(data), "\r ") {
		t.Fatalf("行が増えています: %q", data)
	}
	for i, columns := range []int{7, 7, 5} {
		if got := len(strings.Split(lines[i], ",")); got != columns {
			t.Errorf("%d行目の列数が不正です: %d %q", i+1, got, lines[i])
		}
	}

	config.Matching.OutputPath = filepath.Join(root, "match.json")
	if err := os.WriteFile(config.Matching.OutputPath, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	output := captureLog(t)
	matchmaking.Analyzer(config)
	if !strings.Contains(output.String(), `team="evil， team" win=1 lose=0 error=0`) {
		t.Errorf("解析結果が不正です: %s", output)
	}
	if strings.Contains(output.String(), "team=victim") {
		t.Errorf("偽の行が読まれています: %s", output)
	}
}

func newRealtime(t *testing.T, config model.Config) *service.RealtimeBroadcaster {
	t.Helper()
	realtime, err := service.NewRealtimeBroadcaster(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(realtime.Close)
	return realtime
}
