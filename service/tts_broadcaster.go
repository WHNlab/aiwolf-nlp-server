package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/util"
	"github.com/grafov/m3u8"
)

const (
	playlistFile = "playlist.m3u8"
	// 1ゲームで合成待ちにできる発言数。超えた分は音声化しない。
	ttsQueueSize = 256
)

type TTSBroadcaster struct {
	config  model.TTSBroadcasterConfig
	baseURL *url.URL
	client  *http.Client
	streams sync.Map
}

type Stream struct {
	segmentCounter int64
	playlist       *m3u8.MediaPlaylist
	playlistMu     sync.Mutex
	queue          chan ttsJob
	queueMu        sync.Mutex // closed と queue への送信・close を排他する。
	closed         bool
	done           chan struct{} // ワーカーの終了で閉じる。
}

type ttsJob struct {
	text    string
	speaker int
}

func NewTTSBroadcaster(config model.Config) *TTSBroadcaster {
	baseURL, err := url.Parse(config.TTSBroadcaster.Host)
	if err != nil {
		slog.Error("音声合成サーバのURLの解析に失敗しました", "error", err)
		baseURL = &url.URL{
			Scheme: "http",
			Host:   "localhost:50021",
		}
	}

	return &TTSBroadcaster{
		config:  config.TTSBroadcaster,
		baseURL: baseURL,
		client: &http.Client{
			Timeout: config.TTSBroadcaster.Timeout,
		},
	}
}

func (t *TTSBroadcaster) Start() {
	if err := os.MkdirAll(t.config.SegmentDir, 0755); err != nil {
		slog.Error("セグメントディレクトリの作成に失敗しました", "error", err)
		return
	}
	t.cleanupSegments()
}

func (t *TTSBroadcaster) getStream(id string) *Stream {
	if streamInterface, exists := t.streams.Load(id); exists {
		return streamInterface.(*Stream)
	}
	return nil
}

func (t *TTSBroadcaster) CreateStream(id string) {
	if _, exists := t.streams.Load(id); exists {
		return
	}

	stream := &Stream{
		queue: make(chan ttsJob, ttsQueueSize),
		done:  make(chan struct{}),
	}

	streamDir := t.getSegmentDir(id)
	if err := os.MkdirAll(streamDir, 0755); err != nil {
		slog.Error("ストリームディレクトリの作成に失敗しました", "error", err, "id", id)
		return
	}

	playlist, err := m3u8.NewMediaPlaylist(math.MaxInt16, math.MaxInt16)
	if err != nil {
		slog.Error("プレイリストの作成に失敗しました", "error", err, "id", id)
		return
	}

	playlist.TargetDuration = float64(t.config.TargetDuration.Seconds())
	playlist.SetVersion(3)
	playlist.Closed = false
	stream.playlist = playlist

	if _, loaded := t.streams.LoadOrStore(id, stream); loaded {
		return
	}

	t.writePlaylist(id, stream)
	go t.runStream(id, stream)
	slog.Info("ストリームを作成しました", "id", id)
}

func (t *TTSBroadcaster) cleanupSegments() {
	if err := os.RemoveAll(t.config.SegmentDir); err != nil {
		slog.Error("セグメントディレクトリの削除に失敗しました", "error", err)
		return
	}
	slog.Info("セグメントディレクトリのクリーンアップが完了しました")
	if err := os.MkdirAll(t.config.SegmentDir, 0755); err != nil {
		slog.Error("セグメントディレクトリの作成に失敗しました", "error", err)
		return
	}
}

func (t *TTSBroadcaster) getSegmentDir(id string) string {
	cleanID := filepath.Base(filepath.Clean(id))
	return filepath.Join(t.config.SegmentDir, cleanID)
}

func (t *TTSBroadcaster) writePlaylist(id string, stream *Stream) {
	streamDir := t.getSegmentDir(id)
	playlistPath := filepath.Join(streamDir, playlistFile)

	if err := os.MkdirAll(streamDir, 0755); err != nil {
		slog.Error("プレイリストディレクトリの作成に失敗しました", "error", err, "id", id)
		return
	}

	if err := os.WriteFile(playlistPath, stream.playlist.Encode().Bytes(), 0644); err != nil {
		slog.Error("プレイリストの書き込みに失敗しました", "error", err, "id", id)
	}
}

// BroadcastText は発言を合成待ちに積むだけで、合成の完了を待たない。
func (t *TTSBroadcaster) BroadcastText(id string, text string, speaker int) {
	if text == model.T_SKIP || text == model.T_OVER {
		return
	}
	stream := t.getStream(id)
	if stream == nil {
		return
	}

	stream.queueMu.Lock()
	defer stream.queueMu.Unlock()
	if stream.closed {
		return
	}
	select {
	case stream.queue <- ttsJob{text: text, speaker: speaker}:
	default:
		slog.Warn("音声合成の待ち行列が満杯のため、発言を破棄します", "id", id)
	}
}

// CloseStream は受付を終える。残った発言はワーカーが合成してから終了する。
func (t *TTSBroadcaster) CloseStream(id string) {
	stream := t.getStream(id)
	if stream == nil {
		return
	}

	stream.queueMu.Lock()
	defer stream.queueMu.Unlock()
	if !stream.closed {
		stream.closed = true
		close(stream.queue)
	}
}

// runStream はゲームごとに1つだけ動き、発言順を保って合成する。
func (t *TTSBroadcaster) runStream(id string, stream *Stream) {
	defer close(stream.done)
	defer t.streams.CompareAndDelete(id, stream)
	for job := range stream.queue {
		t.synthesizeJob(id, stream, job)
	}
}

func (t *TTSBroadcaster) synthesizeJob(id string, stream *Stream, job ttsJob) {
	ctx, cancel := context.WithTimeout(context.Background(), t.config.Timeout)
	defer cancel()

	audioQuery, err := t.fetchAudioQuery(ctx, job.text, job.speaker)
	if err != nil {
		slog.Error("オーディオクエリの取得に失敗しました", "error", err, "id", id)
		return
	}

	if err := t.synthesizeAndProcessAudio(ctx, audioQuery, id, stream, job.speaker); err != nil {
		slog.Error("音声合成に失敗しました", "error", err, "id", id)
	}
}

func (t *TTSBroadcaster) fetchAudioQuery(ctx context.Context, text string, speaker int) ([]byte, error) {
	baseURL := *t.baseURL
	baseURL.Path = "/audio_query"
	params := url.Values{}
	params.Add("speaker", fmt.Sprintf("%d", speaker))
	params.Add("text", text)
	baseURL.RawQuery = params.Encode()
	queryURL := baseURL.String()

	req, err := http.NewRequestWithContext(ctx, "POST", queryURL, nil)
	if err != nil {
		return nil, fmt.Errorf("オーディオクエリリクエスト作成に失敗しました: %w", err)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("オーディオクエリ送信に失敗しました: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("オーディオクエリエラー: ステータスコード %d", resp.StatusCode)
	}

	queryParams, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("オーディオクエリ読み取りに失敗しました: %w", err)
	}

	return queryParams, nil
}

func (t *TTSBroadcaster) synthesizeAndProcessAudio(ctx context.Context, queryParams []byte, id string, stream *Stream, speaker int) error {
	baseURL := *t.baseURL
	baseURL.Path = "/synthesis"
	params := url.Values{}
	params.Add("speaker", fmt.Sprintf("%d", speaker))
	baseURL.RawQuery = params.Encode()
	queryURL := baseURL.String()

	req, err := http.NewRequestWithContext(ctx, "POST", queryURL, bytes.NewBuffer(queryParams))
	if err != nil {
		return fmt.Errorf("合成リクエスト作成に失敗しました: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("合成リクエスト送信に失敗しました: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("合成エラー: ステータスコード %d", resp.StatusCode)
	}

	wavData, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("合成データ読み取りに失敗しました: %w", err)
	}

	counter := atomic.AddInt64(&stream.segmentCounter, 1)
	baseName := fmt.Sprintf("segment_%d", counter-1)

	segmentParams := util.ConvertWavToSegmentParams{
		FfmpegPath:      t.config.FfmpegPath,
		FfprobePath:     t.config.FfprobePath,
		DurationArgs:    t.config.DurationArgs,
		ConvertArgs:     t.config.ConvertArgs,
		PreConvertArgs:  t.config.PreConvertArgs,
		SplitArgs:       t.config.SplitArgs,
		TempDir:         t.config.TempDir,
		SegmentDuration: t.config.TargetDuration.Seconds(),
		Data:            wavData,
		BaseDir:         t.getSegmentDir(id),
		BaseName:        baseName,
	}

	// 合成に時間を使い切っても変換できるよう、変換には別の期限を与える。
	convertCtx, cancel := context.WithTimeout(context.Background(), t.config.Timeout)
	defer cancel()

	segmentNames, err := util.ConvertWavToSegment(convertCtx, segmentParams)
	if err != nil {
		return fmt.Errorf("WAVからセグメントへの変換に失敗しました: %w", err)
	}

	t.addSegmentsToPlaylist(convertCtx, id, stream, segmentNames)
	return nil
}

func (t *TTSBroadcaster) addSegmentsToPlaylist(ctx context.Context, id string, stream *Stream, segmentNames []string) {
	if len(segmentNames) == 0 {
		return
	}

	streamDir := t.getSegmentDir(id)

	stream.playlistMu.Lock()
	defer stream.playlistMu.Unlock()

	for _, segmentName := range segmentNames {
		segmentPath := filepath.Join(streamDir, segmentName)
		duration, err := util.GetDuration(ctx, t.config.FfprobePath, t.config.DurationArgs, segmentPath)
		if err != nil {
			slog.Error("セグメント再生時間の取得に失敗しました", "error", err, "id", id, "segment", segmentName)
			duration = t.config.TargetDuration.Seconds()
		}

		if err := stream.playlist.AppendSegment(&m3u8.MediaSegment{
			URI:      segmentName,
			Duration: duration,
		}); err != nil {
			slog.Error("プレイリストへのセグメント追加に失敗しました", "error", err, "id", id, "segment", segmentName)
		}
	}

	t.writePlaylist(id, stream)
}
