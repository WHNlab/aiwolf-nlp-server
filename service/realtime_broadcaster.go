package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

type RealtimeBroadcaster struct {
	config model.RealtimeBroadcasterConfig
	data   sync.Map
	listMu sync.Mutex

	// 遅延書き出しのワーカーを停止時に待つための状態。
	closeMu sync.Mutex
	closed  bool
	flush   chan struct{} // 閉じると残りの遅延を打ち切る。
	workers sync.WaitGroup
}

type RealtimeBroadcasterLog struct {
	id        string
	file      *logFile
	logs      []string
	packetIdx int
	logsMu    sync.Mutex
	updatedAt time.Time
	// 追記に失敗すると行が欠けるため、次回は全体を書き直す。
	needsRewrite bool

	// 以下は遅延が有効な場合だけ使う。done が nil なら即時に書き出す。
	pending []delayedLine
	ending  bool
	wake    chan struct{}
	done    chan struct{}
}

type delayedLine struct {
	data string
	due  time.Time
}

func NewRealtimeBroadcaster(config model.Config) (*RealtimeBroadcaster, error) {
	rb := &RealtimeBroadcaster{
		config: config.RealtimeBroadcaster,
		flush:  make(chan struct{}),
	}
	if err := os.MkdirAll(rb.config.OutputDir, 0755); err != nil {
		return nil, fmt.Errorf("出力ディレクトリの作成に失敗しました: %w", err)
	}
	if err := os.WriteFile(filepath.Join(rb.config.OutputDir, "games.json"), []byte("[]"), 0644); err != nil {
		return nil, fmt.Errorf("ゲーム一覧ファイルの初期化に失敗しました: %w", err)
	}
	slog.Info("リアルタイムブロードキャスターを初期化しました", "output_dir", rb.config.OutputDir)
	return rb, nil
}

func (rb *RealtimeBroadcaster) TrackStartGame(id string, agents []model.AgentView) {
	teamNames := make([]string, 0, len(agents))
	for _, agent := range agents {
		teamNames = append(teamNames, agent.TeamName)
	}

	name := buildLogName(rb.config.Filename, id, teamNames, time.Now())
	gameLog := &RealtimeBroadcasterLog{
		id:        id,
		file:      newLogFile(rb.config.OutputDir, name, ".jsonl", id),
		logs:      make([]string, 0),
		updatedAt: time.Now(),
	}
	// 一覧に載る名前と実ファイル名が一致するよう、公開前に確保する。
	if err := gameLog.file.claim(); err != nil {
		slog.Error("ゲームファイルの作成に失敗しました", "game_id", id, "path", gameLog.file.path(), "error", err)
	}

	rb.closeMu.Lock()
	defer rb.closeMu.Unlock()
	if rb.config.Delay > 0 && !rb.closed {
		gameLog.wake = make(chan struct{}, 1)
		gameLog.done = make(chan struct{})
		rb.workers.Add(1)
		go rb.runDelayed(gameLog)
	}
	rb.data.Store(id, gameLog)
}

// TrackEndGame は遅延中のパケットがあれば、書き出し終えた後の確定をワーカーに任せて戻る。
func (rb *RealtimeBroadcaster) TrackEndGame(id string) error {
	gameLogInterface, exists := rb.data.Load(id)
	if !exists {
		return nil
	}
	gameLog := gameLogInterface.(*RealtimeBroadcasterLog)
	if gameLog.done != nil {
		gameLog.end()
		return nil
	}
	return rb.finish(gameLog)
}

// Close は遅延中のパケットを直ちに書き出し、ワーカーの終了を待つ。
func (rb *RealtimeBroadcaster) Close() {
	rb.closeMu.Lock()
	if !rb.closed {
		rb.closed = true
		close(rb.flush)
		rb.data.Range(func(_, value any) bool {
			if gameLog := value.(*RealtimeBroadcasterLog); gameLog.done != nil {
				gameLog.end()
			}
			return true
		})
	}
	rb.closeMu.Unlock()
	rb.workers.Wait()
}

func (l *RealtimeBroadcasterLog) end() {
	l.logsMu.Lock()
	l.ending = true
	l.logsMu.Unlock()
	l.notify()
}

func (l *RealtimeBroadcasterLog) notify() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// finish は終了したゲームを一覧から外す。
func (rb *RealtimeBroadcaster) finish(gameLog *RealtimeBroadcasterLog) error {
	gameLog.logsMu.Lock()
	err := gameLog.file.saveFinal([]byte(strings.Join(gameLog.logs, "\n")))
	gameLog.logsMu.Unlock()

	rb.data.Delete(gameLog.id)
	rb.writeGamesListFile()
	return err
}

// runDelayed はゲームごとに1つだけ動き、発生順を保ったまま遅らせて書き出す。
func (rb *RealtimeBroadcaster) runDelayed(gameLog *RealtimeBroadcasterLog) {
	defer rb.workers.Done()
	defer close(gameLog.done)
	for {
		gameLog.logsMu.Lock()
		if len(gameLog.pending) == 0 {
			ending := gameLog.ending
			gameLog.logsMu.Unlock()
			if ending {
				break
			}
			<-gameLog.wake
			continue
		}
		next := gameLog.pending[0]
		gameLog.logsMu.Unlock()

		timer := time.NewTimer(time.Until(next.due))
		select {
		case <-timer.C:
		case <-rb.flush:
			timer.Stop()
		}

		gameLog.logsMu.Lock()
		gameLog.pending = gameLog.pending[1:]
		gameLog.writeLine(next.data)
		gameLog.logsMu.Unlock()
		rb.writeGamesListFile()
	}
	rb.finish(gameLog)
}

// writeLine は logsMu を保持して呼ぶ。
func (l *RealtimeBroadcasterLog) writeLine(line string) {
	// 毎パケットでの全書き換え（パケット数に対しO(n^2)）を避け、新規行のみ追記する。
	firstLine := len(l.logs) == 0
	l.logs = append(l.logs, line)
	l.updatedAt = time.Now()
	if l.needsRewrite {
		l.needsRewrite = l.file.save([]byte(strings.Join(l.logs, "\n"))) != nil
	} else if err := appendGameFileLine(l.file, line, firstLine); err != nil {
		slog.Error("ゲームファイルへの追記に失敗しました", "game_id", l.id, "path", l.file.path(), "error", err)
		l.needsRewrite = true
	}
	slog.Info("JSONLファイルにブロードキャストを保存しました", "game_id", l.id)
}

// Emit はゲーム状態スナップショットとイベント固有の情報からパケットを組み立てて配信する。
// パケットのidxはゲーム単位で連番。
func (rb *RealtimeBroadcaster) Emit(id string, state model.GameState, event string, message *string, fromIdx *int, toIdx *int, bubbleIdx *int) {
	gameLogInterface, exists := rb.data.Load(id)
	if !exists {
		return
	}
	gameLog := gameLogInterface.(*RealtimeBroadcasterLog)

	gameLog.logsMu.Lock()
	gameLog.packetIdx++
	packet := model.BroadcastPacket{
		Id:        id,
		Idx:       gameLog.packetIdx,
		Day:       state.Day,
		IsDay:     state.IsDaytime,
		Agents:    state.Agents,
		Event:     event,
		Message:   message,
		FromIdx:   fromIdx,
		ToIdx:     toIdx,
		BubbleIdx: bubbleIdx,
		Timestamp: time.Now().Unix(),
	}
	data, err := json.Marshal(packet)
	if err != nil {
		gameLog.logsMu.Unlock()
		slog.Error("パケットのJSON化に失敗しました", "error", err)
		return
	}
	if gameLog.done != nil {
		if !gameLog.ending {
			gameLog.pending = append(gameLog.pending, delayedLine{data: string(data), due: time.Now().Add(rb.config.Delay)})
		}
		gameLog.logsMu.Unlock()
		gameLog.notify()
		return
	}
	gameLog.writeLine(string(data))
	gameLog.logsMu.Unlock()

	rb.writeGamesListFile()
}

func appendGameFileLine(f *logFile, line string, firstLine bool) (err error) {
	if err := f.claim(); err != nil {
		return err
	}
	if !firstLine {
		line = "\n" + line
	}
	file, err := os.OpenFile(f.path(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(line)
	return errors.Join(writeErr, file.Close())
}

func (rb *RealtimeBroadcaster) writeGamesListFile() {
	type Item struct {
		ID        string    `json:"id"`
		Filename  string    `json:"filename"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	// 複数ゲームから同時に呼ばれても古い一覧で上書きしないよう排他する。
	rb.listMu.Lock()
	defer rb.listMu.Unlock()
	items := make([]Item, 0)
	rb.data.Range(func(_, value any) bool {
		gameLog := value.(*RealtimeBroadcasterLog)
		// updatedAtは所有ゲームのgoroutineがlogsMu下で更新するため、別ゲームからの
		// 一覧更新でも安全に読めるようロックする。
		gameLog.logsMu.Lock()
		item := Item{
			ID:        gameLog.id,
			Filename:  filepath.ToSlash(gameLog.file.name),
			UpdatedAt: gameLog.updatedAt,
		}
		gameLog.logsMu.Unlock()
		items = append(items, item)
		return true
	})

	data, err := json.Marshal(items)
	if err != nil {
		slog.Error("ゲーム一覧のJSON生成に失敗しました", "error", err)
		return
	}
	filePath := filepath.Join(rb.config.OutputDir, "games.json")
	if err := writeFileAtomic(filePath, data); err != nil {
		slog.Error("ゲーム一覧ファイルの作成に失敗しました", "error", err)
		return
	}
	slog.Info("ゲーム一覧ファイルを更新しました", "path", filePath)
}
