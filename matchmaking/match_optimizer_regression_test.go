package matchmaking

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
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
