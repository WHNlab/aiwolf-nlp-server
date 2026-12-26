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
	day      string // YYYY-MM-DD（日本時間）
	spent    float64
	unloaded bool               // 保存済みの利用量をまだ読めていない
	unsaved  bool               // 最新の利用量をまだ保存できていない
	blocked  bool               // 記録が破損したため当日は受け付けない
	matches  map[string]float64 // 試合ごとの利用量。日付をまたいでも引き継ぐ
	matchDay map[string]string  // 試合が最後に利用した日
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

// defaultMatchCapUSD は試合上限を省略した場合の値。
const defaultMatchCapUSD = 1.0

// matchCapUSD は試合上限を決める。指定が不正なら0（受付停止）にし、広い既定値へは置き換えない。
func matchCapUSD(dailyCap float64) float64 {
	raw := os.Getenv("AIWOLF_RENTAL_MATCH_USD")
	if raw == "" {
		limit := math.Min(dailyCap, defaultMatchCapUSD)
		if dailyCap > 0 {
			slog.Warn("AIWOLF_RENTAL_MATCH_USD が未設定のため既定の試合上限を使います", "match_usd", limit)
		}
		return limit
	}
	v := envUSD("AIWOLF_RENTAL_MATCH_USD")
	if v < minAvailableUSD {
		slog.Warn("AIWOLF_RENTAL_MATCH_USD が不正か小さすぎるため、レンタルAIの受付を停止します", "value", raw, "min_usd", minAvailableUSD)
		return 0
	}
	if v > dailyCap {
		slog.Warn("試合上限が日次上限を超えているため、日次上限に合わせます", "match_usd", v, "daily_usd", dailyCap)
		return dailyCap
	}
	return v
}

// NewBudget はdataDir/rental-usage.jsonから利用量を復元する。
// AIWOLF_RENTAL_DAILY_USD が0・未設定、または AIWOLF_RENTAL_MATCH_USD が0・不正なら受付を止める。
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
	// 日付をまたいで再起動しても、試合ごとの利用量は失わない。
	for id, v := range f.Matches {
		b.matches[id] = v
		b.matchDay[id] = f.Day
	}
	if f.Day == b.day {
		b.spent = f.SpentUSD
		b.blocked = f.Blocked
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
		matchDay: map[string]string{},
		day:      today(),
	}
	b.matchCap = matchCapUSD(b.dailyCap)
	return b
}

// budgetZone は日次上限の区切り。実行環境のTZに左右されないよう固定する。
var budgetZone = time.FixedZone("JST", 9*60*60)

func today() string {
	return dayOf(time.Now())
}

func dayOf(t time.Time) string {
	return t.In(budgetZone).Format("2006-01-02")
}

func (b *Budget) DailyCap() float64 { return b.dailyCap }
func (b *Budget) MatchCap() float64 { return b.matchCap }

// rollDay は日付が変わっていればリセットする。b.mu 保持中に呼ぶ。
func (b *Budget) rollDay() {
	if t := today(); t != b.day {
		// 終了通知が届かなかった試合の記録は、丸一日使われなければ捨てる。
		for id := range b.matches {
			if b.matchDay[id] != b.day {
				delete(b.matches, id)
				delete(b.matchDay, id)
			}
		}
		b.day = t
		b.spent = 0
		b.blocked = false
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
	case b.dailyCap > 0 && b.matchCap <= 0:
		return "レンタルAIは現在停止中です"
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
	b.matchDay[roomID] = b.day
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
			cost := amount
			if u.Known && u.InputTokens >= 0 && u.OutputTokens >= 0 {
				cost = float64(u.InputTokens)*costPerInputToken + float64(u.OutputTokens)*costPerOutputToken
			}
			// 日付が変わった後の精算は、新しい日の利用量へ持ち込まない。
			if b.day == day {
				b.spent = math.Max(0, b.spent+cost-amount)
			}
			if used, ok := b.matches[roomID]; ok {
				b.matches[roomID] = math.Max(0, used+cost-amount)
			}
			if err := b.save(); err != nil {
				// 精算額はメモリに残し、次の受付確認で保存し直す。
				b.unsaved = true
				slog.Error("レンタル利用量の保存に失敗しました", "error", err)
			}
		})
	}, nil
}

// EndMatch は終了した試合の利用量を消す。
func (b *Budget) EndMatch(roomID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.matches[roomID]; !ok || !b.recoverStorage() {
		return
	}
	delete(b.matches, roomID)
	delete(b.matchDay, roomID)
	if err := b.save(); err != nil {
		b.unsaved = true
		slog.Error("レンタル利用量の保存に失敗しました", "error", err)
	}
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
