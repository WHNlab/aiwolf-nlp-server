package matchmaking

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/store"
)

func testMatchingConfig(outputPath string, teamCount, gameCount int) model.Config {
	var c model.Config
	c.Matching.OutputPath = outputPath
	c.Matching.TeamCount = teamCount
	c.Matching.GameCount = gameCount
	c.Game.AgentCount = 5
	c.Logic.Roles = map[int]map[string]int{
		5: {"VILLAGER": 3, "SEER": 1, "WEREWOLF": 1},
	}
	return c
}

// Issue #63: 履歴なし(ErrNotExist)のときだけ新規作成されること。
func TestNewMatchOptimizerCreatesWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mo.json")
	mo, err := NewMatchOptimizer(testMatchingConfig(path, 5, 2))
	if err != nil {
		t.Fatalf("新規作成に失敗しました: %v", err)
	}
	if mo == nil || len(mo.ScheduledMatches) == 0 {
		t.Fatal("対戦表が生成されていません")
	}
}

// Issue #63: ErrNotExist 以外の読み込み失敗は履歴喪失を防ぐため起動エラーになること。
func TestNewMatchOptimizerFailsOnReadError(t *testing.T) {
	dir := t.TempDir()
	// output_path としてディレクトリを指定し、ディレクトリ読み込みエラーにする
	if _, err := NewMatchOptimizer(testMatchingConfig(dir, 5, 2)); err == nil {
		t.Fatal("起動エラーが返りませんでした")
	}
	// パースできない内容も起動エラーになること
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{invalid"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewMatchOptimizer(testMatchingConfig(bad, 5, 2)); err == nil {
		t.Fatal("パース失敗時に起動エラーが返りませんでした")
	}
}

// Issue #56: 保存済み対戦表と設定が一致しないとき差分を示すエラーになり、
// 既存ファイルを書き換えないこと。
func TestNewMatchOptimizerRejectsMismatchedConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mo.json")
	if _, err := NewMatchOptimizer(testMatchingConfig(path, 5, 2)); err != nil {
		t.Fatalf("初期作成に失敗しました: %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := testMatchingConfig(path, 13, 2)
	if _, err := NewMatchOptimizer(cfg); err == nil {
		t.Fatal("設定不一致でも起動エラーになりませんでした")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("不一致時に履歴ファイルが書き換えられました")
	}
}

// Issue #56: 0人の役職と欠落を同一視し、一致する設定は読み込みに成功すること。
func TestNewMatchOptimizerAcceptsZeroRoleEquivalence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mo.json")
	mo, err := NewMatchOptimizer(testMatchingConfig(path, 5, 2))
	if err != nil {
		t.Fatalf("初期作成に失敗しました: %v", err)
	}
	// 履歴へ 0人の役職を足しても一致とみなされること
	mo.RoleNumMap[model.R_POSSESSED] = 0
	data, err := json.Marshal(mo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewMatchOptimizer(testMatchingConfig(path, 5, 2)); err != nil {
		t.Fatalf("0人役職の差分で拒否されました: %v", err)
	}
}

// Issue #61: game_count が0以下、または team_count が役職数の合計未満の設定は拒否されること。
func TestNewMatchOptimizerRejectsInvalidMatchingConfig(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewMatchOptimizer(testMatchingConfig(filepath.Join(dir, "a.json"), 5, 0)); err == nil {
		t.Fatal("game_count=0 で起動エラーが返りませんでした")
	}
	// team_count=4 は役職数の合計5を下回る
	if _, err := NewMatchOptimizer(testMatchingConfig(filepath.Join(dir, "b.json"), 4, 2)); err == nil {
		t.Fatal("team_count不足で起動エラーが返りませんでした")
	}
	if _, err := NewMatchOptimizerFromConfig(testMatchingConfig(filepath.Join(dir, "c.json"), 4, 2)); err == nil {
		t.Fatal("FromConfigでもteam_count不足で起動エラーが返りませんでした")
	}
}

// Issue #61: 空の対戦表が保存された履歴は読み込みを拒否すること。
func TestNewMatchOptimizerRejectsEmptyStoredMatches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mo.json")
	data := `{
		"infinite_loop": false,
		"team_count": 5,
		"game_count": 2,
		"role_num_map": {"VILLAGER": 3, "SEER": 1, "WEREWOLF": 1},
		"idx_team_map": {},
		"scheduled_matches": [],
		"ended_matches": []
	}`
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewMatchOptimizer(testMatchingConfig(path, 5, 2)); err == nil {
		t.Fatal("空の対戦表を読み込んでしまいました")
	}
}

// Issue #61: 縮約で予定が減った履歴は、件数が game_count と違っても読み込めること。
func TestNewMatchOptimizerAcceptsReducedMatches(t *testing.T) {
	cfg := testMatchingConfig(filepath.Join(t.TempDir(), "mo.json"), 5, 3)
	mo, err := NewMatchOptimizer(cfg)
	if err != nil {
		t.Fatalf("初期作成に失敗しました: %v", err)
	}
	mo.ScheduledMatches = mo.ScheduledMatches[:1]
	if err := mo.save(); err != nil {
		t.Fatal(err)
	}
	loaded, err := NewMatchOptimizer(cfg)
	if err != nil {
		t.Fatalf("縮約済みの履歴が拒否されました: %v", err)
	}
	if len(loaded.ScheduledMatches) != 1 {
		t.Fatalf("予定の件数が変わっています: %d", len(loaded.ScheduledMatches))
	}
}

// Issue #61: game_count件に満たない解は採用しないこと。
func TestAppendLockedRejectsShortSolutions(t *testing.T) {
	mo := &MatchOptimizer{
		store:            store.NewFileMatchOptimizerStore(filepath.Join(t.TempDir(), "mo.json")),
		TeamCount:        3,
		GameCount:        5,
		RoleNumMap:       map[model.Role]int{model.R_VILLAGER: 5},
		IdxTeamMap:       map[int]string{},
		ScheduledMatches: []model.MatchWeight{},
	}
	// team_count=3 < 役職数5 のため game_count 件の対戦表は生成できない
	if err := mo.appendLocked(); err == nil {
		t.Fatal("役職数が不足しているのに対戦表が採用されました")
	}
	if len(mo.ScheduledMatches) != 0 {
		t.Fatal("要件を満たさない解が採用されました")
	}
}

// Issue #92: 失敗して戻った対戦は重み0となり、未実施の対戦より後に選ばれること。
func TestFailedMatchIsSelectedAfterUnplayed(t *testing.T) {
	srv, srvCh := newWSServer(t)
	mo := newOptimizerWithMatches(t, []model.MatchWeight{
		model.NewMatchWeight(map[model.Role][]int{model.R_VILLAGER: {0}}),
		model.NewMatchWeight(map[model.Role][]int{model.R_VILLAGER: {1}}),
	})
	mo.IdxTeamMap[0] = "teamA"
	mo.IdxTeamMap[1] = "teamB"

	wr := &WaitingRoom{agentCount: 5}
	connA, _ := newTestConnection(t, srv, srvCh, "a1", false)
	connB, _ := newTestConnection(t, srv, srvCh, "b1", false)
	wr.AddConnection("teamA", connA)
	wr.AddConnection("teamB", connB)

	firstID, _, err := mo.ReserveMatch(wr)
	if err != nil {
		t.Fatalf("1回目の予約に失敗しました: %v", err)
	}
	mo.SetMatchFailureByID(firstID)
	var otherID string
	for _, m := range mo.ScheduledMatches {
		if m.ID != firstID {
			otherID = m.ID
		}
	}

	connA2, _ := newTestConnection(t, srv, srvCh, "a2", false)
	connB2, _ := newTestConnection(t, srv, srvCh, "b2", false)
	wr.AddConnection("teamA", connA2)
	wr.AddConnection("teamB", connB2)

	secondID, _, err := mo.ReserveMatch(wr)
	if err != nil {
		t.Fatalf("2回目の予約に失敗しました: %v", err)
	}
	if secondID != otherID {
		t.Errorf("失敗した対戦より未実施の対戦が先に選ばれる必要があります: %s", secondID)
	}
}

// Issue #57: 縮約がチーム名経由でインデックスを変換し、終了1件につき予定を
// 1件だけ削除すること。
func TestReductionConvertsByTeamName(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "src.json")
	dstPath := filepath.Join(dir, "dst.json")

	src := &MatchOptimizer{
		TeamCount:  3,
		GameCount:  3,
		RoleNumMap: map[model.Role]int{model.R_VILLAGER: 3},
		// 縮約元: 0:A, 1:B, 2:C。終了した対戦は {A,A,B} と、
		// 0:B に化けると予定の {B,B,C} を誤って消す未登録チーム入りの1件
		IdxTeamMap:   map[int]string{0: "A", 1: "B", 2: "C"},
		EndedMatches: []map[model.Role][]int{{model.R_VILLAGER: {0, 0, 1}}, {model.R_VILLAGER: {-1, -1, 2}}},
	}
	dst := &MatchOptimizer{
		TeamCount:  3,
		GameCount:  3,
		RoleNumMap: map[model.Role]int{model.R_VILLAGER: 3},
		// 縮約先: 0:B, 1:C, 2:A (チームとインデックスの対応が違う)
		IdxTeamMap:   map[int]string{0: "B", 1: "C", 2: "A"},
		EndedMatches: []map[model.Role][]int{},
		ScheduledMatches: []model.MatchWeight{
			// {0,0,1} はチーム名では {B,B,C} で別の対戦。残るべき。
			{RoleIdxs: map[model.Role][]int{model.R_VILLAGER: {0, 0, 1}}, Weight: 1},
			// {2,2,0} はチーム名で {A,A,B}。終了した対戦。重複2件のうち1件だけ消える。
			{RoleIdxs: map[model.Role][]int{model.R_VILLAGER: {2, 2, 0}}, Weight: 1},
			{RoleIdxs: map[model.Role][]int{model.R_VILLAGER: {2, 2, 0}}, Weight: 1},
		},
	}
	for path, mo := range map[string]*MatchOptimizer{srcPath: src, dstPath: dst} {
		data, err := json.Marshal(mo)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}

	Reduction(testMatchingConfig(srcPath, 3, 3), testMatchingConfig(dstPath, 3, 3))

	data, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	var after MatchOptimizer
	if err := json.Unmarshal(data, &after); err != nil {
		t.Fatal(err)
	}
	if len(after.ScheduledMatches) != 2 {
		t.Fatalf("終了1件につき予定は1件だけ削除されるべきです: %d件残っています", len(after.ScheduledMatches))
	}
	matched := 0
	decoy := 0
	for _, m := range after.ScheduledMatches {
		if m.Equal(model.MatchWeight{RoleIdxs: map[model.Role][]int{model.R_VILLAGER: {2, 2, 0}}}) {
			matched++
		}
		if m.Equal(model.MatchWeight{RoleIdxs: map[model.Role][]int{model.R_VILLAGER: {0, 0, 1}}}) {
			decoy++
		}
	}
	if matched != 1 || decoy != 1 {
		t.Fatalf("チーム名対応で誤ったマッチが削除されました: matched=%d decoy=%d", matched, decoy)
	}
}

// Issue #57: チーム名集合が一致しないとき保存せず中止すること。
func TestReductionAbortsOnTeamMismatch(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "src.json")
	dstPath := filepath.Join(dir, "dst.json")

	src := &MatchOptimizer{
		IdxTeamMap:   map[int]string{0: "A", 1: "B", 2: "C"},
		EndedMatches: []map[model.Role][]int{{model.R_VILLAGER: {0, 1, 2}}},
	}
	dst := &MatchOptimizer{
		IdxTeamMap:   map[int]string{0: "A", 1: "B", 2: "D"},
		EndedMatches: []map[model.Role][]int{},
		ScheduledMatches: []model.MatchWeight{
			{RoleIdxs: map[model.Role][]int{model.R_VILLAGER: {0, 1, 2}}, Weight: 1},
		},
	}
	for path, mo := range map[string]*MatchOptimizer{srcPath: src, dstPath: dst} {
		data, err := json.Marshal(mo)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatal(err)
	}

	Reduction(testMatchingConfig(srcPath, 3, 3), testMatchingConfig(dstPath, 3, 3))

	after, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("チーム不一致なのに縮約先が書き換えられました")
	}
}
