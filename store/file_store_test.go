package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Issue #62: 保存が一時ファイル経由の原子的な置き換えで行われ、
// ディレクトリ作成・内容・パーミションが正しいこと。
func TestFileStoreSaveAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "match_optimizer.json")
	st := NewFileMatchOptimizerStore(path)

	if err := st.Save([]byte(`{"a":1}`)); err != nil {
		t.Fatalf("保存に失敗しました: %v", err)
	}
	data, err := st.Load()
	if err != nil {
		t.Fatalf("読み込みに失敗しました: %v", err)
	}
	if !bytes.Equal(data, []byte(`{"a":1}`)) {
		t.Fatalf("内容が一致しません: %s", data)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("statに失敗しました: %v", err)
	}
	if info.Mode().Perm() != 0644 {
		t.Fatalf("パーミションが0644ではありません: %v", info.Mode().Perm())
	}
	// 一時ファイルが残っていないこと
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "match_optimizer.json" {
			t.Fatalf("一時ファイルが残っています: %s", e.Name())
		}
	}

	// 既存ファイルの上書きも成功し、内容が完全に置き換わること
	if err := st.Save([]byte(`{"b":2}`)); err != nil {
		t.Fatalf("上書きに失敗しました: %v", err)
	}
	data, err = st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, []byte(`{"b":2}`)) {
		t.Fatalf("内容が一致しません: %s", data)
	}
}

// Issue #62: 保存先が作れない場合にエラーが返ること。
func TestFileStoreSaveError(t *testing.T) {
	dir := t.TempDir()
	// ファイルをディレクトリとして使おうとするパスで失敗させる
	file := filepath.Join(dir, "blocker")
	if err := os.WriteFile(file, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	st := NewFileMatchOptimizerStore(filepath.Join(file, "mo.json"))
	if err := st.Save([]byte(`{}`)); err == nil {
		t.Fatal("エラーが返りませんでした")
	}
}
