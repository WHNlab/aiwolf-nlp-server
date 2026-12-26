package matchmaking

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

// Issue #95: 64KBを超える行を含むログファイルも読めること。
// 既定のスキャナ上限では途中で失敗し、以降の行が集計されなかった。
func TestAnalyzeGameLogFileReadsLongLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "g.log")
	content := "0,status,x,VILLAGER,ALIVE,teamA1\n" +
		strings.Repeat("x", 200*1024) + "\n" +
		"0,result,x,x,VILLAGER\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	stats, ok := analyzeGameLogFile(path)
	if !ok {
		t.Fatal("長い行を含むファイルが読めませんでした")
	}
	if stats.teamsRole["teamA"] != model.R_VILLAGER {
		t.Fatalf("役職が解析されていません: %v", stats.teamsRole)
	}
	if stats.winSide == nil || *stats.winSide != model.T_VILLAGER {
		t.Fatal("結果が解析されていません")
	}
}

// Issue #95: 開けないファイルや読み取りに失敗するファイルは集計対象から外れること。
func TestAnalyzeGameLogFileUnreadable(t *testing.T) {
	if _, ok := analyzeGameLogFile(filepath.Join(t.TempDir(), "missing.log")); ok {
		t.Fatal("存在しないファイルが読めてしまいました")
	}
	// ディレクトリはOpenできても読み取りで失敗する
	if _, ok := analyzeGameLogFile(t.TempDir()); ok {
		t.Fatal("ディレクトリが読めてしまいました")
	}
}
