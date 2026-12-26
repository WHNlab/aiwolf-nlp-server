package util

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/exp/slog"
)

// 打ち切り後も子プロセスがパイプを握り続けると Output が戻らないため、待ち時間を区切る。
const commandWaitDelay = time.Second

func executeCommand(ctx context.Context, name string, arg ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, arg...)
	cmd.WaitDelay = commandWaitDelay
	out, err := cmd.Output()
	if err != nil {
		slog.Error("コマンドの実行に失敗しました", "name", name, "arg", arg, "error", err)
		return nil, err
	}
	slog.Debug("コマンドの実行に成功しました", "name", name, "arg", arg, "output", string(out))
	return out, nil
}

type ConvertWavToSegmentParams struct {
	FfmpegPath      string
	FfprobePath     string
	DurationArgs    []string
	ConvertArgs     []string
	PreConvertArgs  []string
	SplitArgs       []string
	TempDir         string
	SegmentDuration float64
	Data            []byte
	BaseDir         string
	BaseName        string
}

func ConvertWavToSegment(ctx context.Context, params ConvertWavToSegmentParams) ([]string, error) {
	tempFile, err := os.CreateTemp(params.TempDir, params.BaseName+"*.wav")
	if err != nil {
		return nil, err
	}
	tempPath := tempFile.Name()
	defer os.Remove(tempPath)

	if _, err := tempFile.Write(params.Data); err != nil {
		tempFile.Close()
		return nil, err
	}
	tempFile.Close()

	duration, err := GetDuration(ctx, params.FfprobePath, params.DurationArgs, tempPath)
	if err != nil {
		return nil, err
	}

	if duration <= params.SegmentDuration {
		segmentName := params.BaseName + ".ts"
		segmentPath := filepath.Join(params.BaseDir, segmentName)
		args := []string{"-i", tempPath}
		args = append(args, params.ConvertArgs...)
		args = append(args, segmentPath)

		if _, err := executeCommand(ctx, params.FfmpegPath, args...); err != nil {
			slog.Error("音声ファイルの変換に失敗しました", "error", err)
			return nil, err
		}
		slog.Info("音声ファイルの変換が完了しました", "segmentPath", segmentPath)
		return []string{segmentName}, nil
	}

	tempDir, err := os.MkdirTemp(params.TempDir, params.BaseName+"*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tempDir)

	aacPath := filepath.Join(tempDir, params.BaseName+".aac")
	convertArgs := []string{"-i", tempPath}
	convertArgs = append(convertArgs, params.PreConvertArgs...)
	convertArgs = append(convertArgs, aacPath)

	if _, err := executeCommand(ctx, params.FfmpegPath, convertArgs...); err != nil {
		slog.Error("音声ファイルの事前変換に失敗しました", "error", err)
		return nil, err
	}
	slog.Info("音声ファイルの事前変換が完了しました", "outputPath", aacPath)

	segmentCount := int(math.Ceil(duration / params.SegmentDuration))
	segmentNames := make([]string, segmentCount)
	for i := range segmentCount {
		segmentName := fmt.Sprintf("%s_%d.ts", params.BaseName, i)
		segmentNames[i] = segmentName
		segmentPath := filepath.Join(params.BaseDir, segmentName)
		startTime := float64(i) * params.SegmentDuration
		segmentDuration := params.SegmentDuration
		if i == segmentCount-1 {
			segmentDuration = duration - startTime
		}
		splitArgs := []string{"-i", aacPath, "-ss", fmt.Sprintf("%f", startTime), "-t", fmt.Sprintf("%f", segmentDuration)}
		splitArgs = append(splitArgs, params.SplitArgs...)
		splitArgs = append(splitArgs, segmentPath)
		if _, err := executeCommand(ctx, params.FfmpegPath, splitArgs...); err != nil {
			slog.Error("音声ファイルの分割に失敗しました", "error", err)
			return nil, err
		}
		slog.Info("音声ファイルの分割が完了しました", "segmentPath", segmentPath)
	}
	slog.Info("音声ファイルのセグメント化が完了しました", "segmentCount", segmentCount)
	return segmentNames, nil
}

func GetDuration(ctx context.Context, ffprobePath string, args []string, targetPath string) (float64, error) {
	if _, err := os.Stat(targetPath); os.IsNotExist(err) {
		return 0, err
	}
	// 設定のスライスは複数ゲームで共有するため、複製してから追加する。
	args = append(slices.Clone(args), targetPath)

	out, err := executeCommand(ctx, ffprobePath, args...)
	if err != nil {
		return 0, err
	}

	var duration float64
	if _, err := fmt.Sscanf(string(out), "%f", &duration); err != nil {
		slog.Error("音声ファイルの長さの取得に失敗しました", "error", err)
		return 0, err
	}
	slog.Info("音声ファイルの長さを取得しました", "duration", duration)
	return duration, nil
}
