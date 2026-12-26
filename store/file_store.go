package store

import (
	"os"
	"path/filepath"
)

type FileMatchOptimizerStore struct {
	path string
}

func NewFileMatchOptimizerStore(path string) *FileMatchOptimizerStore {
	return &FileMatchOptimizerStore{path: path}
}

func (s *FileMatchOptimizerStore) Load() ([]byte, error) {
	return os.ReadFile(s.path)
}

// Save は同一ディレクトリの一時ファイルに書き込んでから Rename し、
// 途中停止で既存の履歴が途中で切れた状態にならないようにする。
func (s *FileMatchOptimizerStore) Save(data []byte) error {
	return saveAtomic(s.path, ".match_optimizer-*", data, 0755, 0644)
}

func saveAtomic(path, pattern string, data []byte, dirMode, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
