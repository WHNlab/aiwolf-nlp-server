package service

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

const (
	finalSaveAttempts = 3
	finalSaveInterval = 100 * time.Millisecond
)

// logFile は1ゲーム分のログファイル。呼び出し側が排他して使う。
type logFile struct {
	gameID  string
	dir     string
	name    string // 拡張子なし。確保できた時点で衝突回避後の名前になる。
	ext     string
	claimed bool
}

func newLogFile(dir string, name string, ext string, gameID string) *logFile {
	return &logFile{dir: dir, name: name, ext: ext, gameID: gameID}
}

func (f *logFile) path() string {
	return filepath.Join(f.dir, f.name+f.ext)
}

// claim は他のゲームと同じ名前を使わないよう、ファイルを排他的に作成する。
func (f *logFile) claim() error {
	if f.claimed {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(f.path()), 0755); err != nil {
		return fmt.Errorf("出力ディレクトリの作成に失敗しました: %w", err)
	}
	base := f.name
	for i := range 100 {
		name := base
		if i == 1 {
			name = base + "_" + f.gameID
		} else if i > 1 {
			name = fmt.Sprintf("%s_%s_%d", base, f.gameID, i)
		}
		file, err := os.OpenFile(filepath.Join(f.dir, name+f.ext), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("ログファイルの作成に失敗しました: %w", err)
		}
		f.name = name
		f.claimed = true
		if err := file.Close(); err != nil {
			return fmt.Errorf("ログファイルのクローズに失敗しました: %w", err)
		}
		return nil
	}
	return errors.New("ログファイル名の衝突を回避できませんでした")
}

func (f *logFile) write(data []byte) error {
	if err := f.claim(); err != nil {
		return err
	}
	return writeFileAtomic(f.path(), data)
}

func (f *logFile) save(data []byte) error {
	err := f.write(data)
	if err != nil {
		slog.Error("ログの保存に失敗しました", "game_id", f.gameID, "path", f.path(), "error", err)
	}
	return err
}

// saveFinal はこの後データを破棄するため、再試行し、それでも失敗すれば別の場所へ退避する。
func (f *logFile) saveFinal(data []byte) error {
	var err error
	for i := range finalSaveAttempts {
		if i > 0 {
			time.Sleep(finalSaveInterval)
		}
		if err = f.save(data); err == nil {
			return nil
		}
	}
	recovered, recoverErr := writeRecoveryFile(f.gameID+"-*"+f.ext, data)
	if recoverErr != nil {
		// 退避もできない場合は、サーバログから復元できるように本文を残す。
		slog.Error("ログの退避に失敗しました", "game_id", f.gameID, "path", f.path(), "error", recoverErr, "data", string(data))
		return errors.Join(err, recoverErr)
	}
	slog.Error("ログを別の場所へ退避しました", "game_id", f.gameID, "path", f.path(), "recovery_path", recovered)
	return err
}

func writeRecoveryFile(pattern string, data []byte) (string, error) {
	dir, err := os.MkdirTemp("", "aiwolf-log-recovery-*")
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return "", err
	}
	return file.Name(), nil
}

// writeFileAtomic は途中で失敗しても既存の内容が壊れないよう、一時ファイルから置き換える。
func writeFileAtomic(path string, data []byte) (err error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return fmt.Errorf("一時ファイルの作成に失敗しました: %w", err)
	}
	defer func() {
		if err != nil {
			os.Remove(file.Name())
		}
	}()
	_, writeErr := file.Write(data)
	chmodErr := file.Chmod(0644)
	if err := errors.Join(writeErr, chmodErr, file.Close()); err != nil {
		return fmt.Errorf("一時ファイルの書き込みに失敗しました: %w", err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("ファイルの置き換えに失敗しました: %w", err)
	}
	return nil
}
