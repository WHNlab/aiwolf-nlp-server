package rental

import (
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// gpt-5.6-luna の単価（USD/1M tokens）。料金が変わったらここを更新する。
const (
	costPerInputToken  = 0.20 / 1_000_000
	costPerOutputToken = 1.20 / 1_000_000
	// 受付を続けられる残予算の目安。呼び出しごとの予約額は入力サイズから計算する。
	minAvailableUSD = 0.004
	// APIが付加する区切りなど、本文に現れない入力トークンの余裕。
	inputTokenMargin = 512
)

// estimateCost は1呼び出しの費用の上限を返す。トークン数はバイト数を超えない。
func estimateCost(requestBytes int) float64 {
	return float64(requestBytes+inputTokenMargin)*costPerInputToken + maxOutputTokens*costPerOutputToken
}

// Budget は日次・試合ごとの利用量を管理し、JSONファイルへ永続化する。
type Budget struct {
	mu       sync.Mutex
	path     string // "" ならメモリのみ
	dailyCap float64
	matchCap float64
	day      string // YYYY-MM-DD（ローカル日付）
	spent    float64
	unloaded bool // 保存済みの利用量をまだ読めていない
	unsaved  bool // 最新の利用量をまだ保存できていない
	blocked  bool // 記録が破損したため当日は受け付けない
	matches  map[string]float64
}

type usageFile struct {
	Day      string             `json:"day"`
	SpentUSD float64            `json:"spent_usd"`
	Matches  map[string]float64 `json:"matches,omitempty"`
	Blocked  bool               `json:"blocked,omitempty"`
}

func envUSD(key string) float64 {
	v, err := strconv.ParseFloat(os.Getenv(key), 64)
	if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// NewBudget はdataDir/rental-usage.jsonから利用量を復元する。
// AIWOLF_RENTAL_DAILY_USD / AIWOLF_RENTAL_MATCH_USD が0・未設定なら受付を止める。
func NewBudget(dataDir string) *Budget {
	b := NewBudgetInMemory()
	if dataDir == "" {
		dataDir = "data"
	}
	b.path = filepath.Join(dataDir, "rental-usage.json")
	b.unloaded = true
	if err := b.load(); err != nil {
		slog.Error("レンタル利用量を読み込めないため受付を停止します", "path", b.path, "error", err)
	}
	return b
}

// load は保存済みの利用量を読み込む。失敗した間は unloaded のままにして上書きを防ぐ。
func (b *Budget) load() error {
	data, err := os.ReadFile(b.path)
	if err != nil {
		if os.IsNotExist(err) {
			b.unloaded = false
			return nil
		}
		return err
	}
	var f usageFile
	if err := json.Unmarshal(data, &f); err != nil {
		return b.quarantine(data, err)
	}
	b.unloaded = false
	if f.Day == b.day {
		b.spent = f.SpentUSD
		b.blocked = f.Blocked
		if f.Matches != nil {
			b.matches = f.Matches
		}
		slog.Info("レンタル利用量を復元しました", "day", f.Day, "spent_usd", f.SpentUSD)
	} else {
		slog.Info("日付が変わったためレンタル利用量をリセットします", "saved", f.Day, "today", b.day)
	}
	return nil
}

// quarantine は破損した記録を退避する。利用額が不明なまま0から再開すると
// 上限を超え得るので、当日は停止する印を保存する。
func (b *Budget) quarantine(data []byte, cause error) error {
	backup := b.path + ".corrupt-" + time.Now().Format("20060102-150405.000000000")
	// 停止の印を書く前に落ちても再起動で再検出できるよう、移動ではなく複製してから置き換える。
	if err := writeSynced(backup, data); err != nil {
		return err
	}
	slog.Error("レンタル利用量の記録が破損しているため退避し、本日の受付を停止します", "path", b.path, "backup", backup, "error", cause)
	b.unloaded = false
	b.blocked = true
	if err := b.save(); err != nil {
		b.unsaved = true
		slog.Error("レンタル利用量を保存できません", "error", err)
	}
	return nil
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		// 再試行のたびに書きかけが残らないようにする。
		os.Remove(path)
	}
	return err
}

// NewBudgetInMemory は永続化しないBudgetを返す。
func NewBudgetInMemory() *Budget {
	b := &Budget{
		dailyCap: envUSD("AIWOLF_RENTAL_DAILY_USD"),
		matches:  map[string]float64{},
		day:      today(),
	}
	b.matchCap = envUSD("AIWOLF_RENTAL_MATCH_USD")
	if b.matchCap <= 0 || b.matchCap > b.dailyCap {
		b.matchCap = b.dailyCap
		if b.matchCap > 1.0 {
			b.matchCap = 1.0
		}
	}
	return b
}

func today() string {
	return time.Now().Format("2006-01-02")
}

func (b *Budget) DailyCap() float64 { return b.dailyCap }
func (b *Budget) MatchCap() float64 { return b.matchCap }

// rollDay は日付が変わっていればリセットする。b.mu 保持中に呼ぶ。
func (b *Budget) rollDay() {
	if t := today(); t != b.day {
		b.day = t
		b.spent = 0
		b.blocked = false
		b.matches = map[string]float64{}
	}
}

// recoverStorage は読込・保存の失敗を再試行し、記録できる状態かを返す。b.mu 保持中に呼ぶ。
func (b *Budget) recoverStorage() bool {
	b.rollDay()
	if b.unloaded {
		if b.load() != nil {
			return false
		}
		slog.Info("レンタル利用量の読み込みが回復しました")
	}
	if b.unsaved {
		if b.save() != nil {
			return false
		}
		b.unsaved = false
		slog.Info("レンタル利用量の保存が回復しました")
	}
	return true
}

// StopReason は受付を止めている理由をユーザー向けに返す。受け付けられる場合は空文字。
func (b *Budget) StopReason() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case !b.recoverStorage():
		return "利用量を記録できないため、レンタルAIの受付を停止しています"
	case b.blocked:
		return "利用量の記録が破損していたため、本日はレンタルAIの受付を停止しています"
	case b.dailyCap > 0 && b.spent+minAvailableUSD > b.dailyCap:
		return "本日のレンタルAIの利用上限に達しました"
	}
	return ""
}

// Reserve は試行ごとに日次・部屋の上限を確認し、返却関数で実利用分に精算する。
func (b *Budget) Reserve(roomID string, amount float64) (func(usage), error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.recoverStorage() || b.blocked {
		return nil, errStorage
	}
	if b.dailyCap <= 0 || b.spent+amount > b.dailyCap || b.matches[roomID]+amount > b.matchCap {
		return nil, errBudget
	}
	// 応答前の再起動でも予約を失わないよう、上限額を先に記録する。
	b.spent += amount
	b.matches[roomID] += amount
	if err := b.save(); err != nil {
		// 送信しない呼び出しの予約は戻す。
		b.spent -= amount
		b.matches[roomID] -= amount
		b.unsaved = true
		slog.Error("レンタル利用量を保存できないため受付を停止します", "error", err)
		return nil, errStorage
	}
	day := b.day
	var once sync.Once
	return func(u usage) {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.rollDay()
			if b.day != day {
				return
			}
			cost := amount
			if u.Known && u.InputTokens >= 0 && u.OutputTokens >= 0 {
				cost = float64(u.InputTokens)*costPerInputToken + float64(u.OutputTokens)*costPerOutputToken
			}
			b.spent = math.Max(0, b.spent+cost-amount)
			b.matches[roomID] = math.Max(0, b.matches[roomID]+cost-amount)
			if err := b.save(); err != nil {
				// 精算額はメモリに残し、次の受付確認で保存し直す。
				b.unsaved = true
				slog.Error("レンタル利用量の保存に失敗しました", "error", err)
			}
		})
	}, nil
}

// save はJSONへ原子的に書き出す。b.mu 保持中に呼ぶ。
func (b *Budget) save() error {
	if b.path == "" {
		return nil
	}
	f := usageFile{Day: b.day, SpentUSD: b.spent, Matches: b.matches, Blocked: b.blocked}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(b.path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(b.path), ".rental-usage-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	// 電源断で空のファイルに置き換わらないよう、rename前に書き切る。
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), b.path)
}
