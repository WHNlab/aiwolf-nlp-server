package rental

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand"
	"net/http"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/gorilla/websocket"
)

const (
	// apiCallTimeout は1回のOpenAI呼び出しの上限。
	apiCallTimeout = 15 * time.Second
	// actionSafetyMargin はゲームのaction期限より手前で応答を諦める余白。
	actionSafetyMargin = 3 * time.Second
	// 未処理の助言の上限。超えた分は古いものから捨てる。
	maxPendingAdvice      = 10
	maxPendingAdviceRunes = 4000
	// dialTimeout は内部WS接続の上限。
	dialTimeout = 10 * time.Second
)

// 受信パケットの最小限の型。model.Packet はアンマーシャルに向かない
// （Requestが独自Marshal）ため、必要なフィールドだけを独自に復号する。
type packetIn struct {
	Request        string     `json:"request"`
	Info           *infoIn    `json:"info"`
	Setting        *settingIn `json:"setting"`
	TalkHistory    []talkIn   `json:"talk_history"`
	WhisperHistory []talkIn   `json:"whisper_history"`
}

type infoIn struct {
	Day            int               `json:"day"`
	Agent          json.RawMessage   `json:"agent"`
	RoleMap        map[string]string `json:"role_map"`
	StatusMap      map[string]string `json:"status_map"`
	DivineResult   *judgeIn          `json:"divine_result"`
	MediumResult   *judgeIn          `json:"medium_result"`
	ExecutedAgent  json.RawMessage   `json:"executed_agent"`
	AttackedAgent  json.RawMessage   `json:"attacked_agent"`
	VoteList       []voteIn          `json:"vote_list"`
	AttackVoteList []voteIn          `json:"attack_vote_list"`
	RemainCount    *int              `json:"remain_count"`
	RemainLength   *int              `json:"remain_length"`
	RemainSkip     *int              `json:"remain_skip"`
	OwnerMessages  []string          `json:"owner_messages"`
	KeyPhrase      string            `json:"key_phrase"`
	Profile        *string           `json:"profile"`
}

type settingIn struct {
	Timeout struct {
		Action     int64 `json:"action"`
		Response   int64 `json:"response"`
		Acceptable int64 `json:"acceptable"`
	} `json:"timeout"`
	Talk    talkSettingIn `json:"talk"`
	Whisper talkSettingIn `json:"whisper"`
	Vote    struct {
		AllowSelfVote bool `json:"allow_self_vote"`
	} `json:"vote"`
	AttackVote struct {
		AllowSelfVote bool `json:"allow_self_vote"`
		AllowNoTarget bool `json:"allow_no_target"`
	} `json:"attack_vote"`
}

type talkSettingIn = model.TalkSetting

type talkIn struct {
	Day   int    `json:"day"`
	Turn  int    `json:"turn"`
	Agent string `json:"agent"`
	Text  string `json:"text"`
	Skip  bool   `json:"skip"`
	Over  bool   `json:"over"`
}

type judgeIn struct {
	Day    int    `json:"day"`
	Agent  string `json:"agent"`
	Target string `json:"target"`
	Result string `json:"result"`
}

type voteIn struct {
	Day    int    `json:"day"`
	Agent  string `json:"agent"`
	Target string `json:"target"`
}

var actionRequests = map[string]bool{
	"TALK": true, "WHISPER": true, "VOTE": true,
	"DIVINE": true, "GUARD": true, "ATTACK": true,
}

type worker struct {
	mgr     *Manager
	room    *room.Room
	seat    *room.Seat
	name    string
	skill   string
	onState func(state, msg string)

	ctx       context.Context
	cancel    context.CancelFunc
	conn      *websocket.Conn
	token     string // 接続時に確定した内部トークン。再Attachと区別する
	seatToken string

	mu       sync.Mutex
	started  bool // INITIALIZE を受けて試合が始まった
	finished bool
	degraded bool // API失敗が続いたため代替動作へ固定
	calls    int  // この席のAPI呼び出し回数（再試行込み）
	failures int  // 連続失敗回数
	setting  settingIn
	info     infoIn // 直近のinfo
	talks    []talkIn
	whispers []talkIn
	// サーバは前日分しか送らないため、この席が受け取った結果を日付ごとに残す。
	history map[int]dayRecord
	// サーバは全パケットで受信箱を空にするため、AIが読むまでここに保持する。
	advice    []pendingAdvice
	adviceSeq int
}

type pendingAdvice struct {
	seq  int
	text string
}

// addAdviceLocked は w.mu 保持中に呼ぶ。
func (w *worker) addAdviceLocked(text string) {
	w.adviceSeq++
	w.advice = append(w.advice, pendingAdvice{seq: w.adviceSeq, text: text})
	total := 0
	for _, a := range w.advice {
		total += utf8.RuneCountInString(a.text)
	}
	for len(w.advice) > 0 && (len(w.advice) > maxPendingAdvice || total > maxPendingAdviceRunes) {
		total -= utf8.RuneCountInString(w.advice[0].text)
		w.advice = w.advice[1:]
	}
}

// consumeAdvice はAIに渡した範囲だけを消す。生成中に届いた分は残る。
func (w *worker) consumeAdvice(sent adviceRange) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.advice = slices.DeleteFunc(w.advice, func(a pendingAdvice) bool {
		return a.seq >= sent.from && a.seq <= sent.to
	})
}

func newWorker(m *Manager, r *room.Room, seat *room.Seat, name, skill, token string, onState func(state, msg string)) *worker {
	ctx, cancel := context.WithCancel(context.Background())
	// NAME応答は改行までを名前として読まれるため、制御文字は空白へ置き換える。
	name = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r < 0x20 {
			return ' '
		}
		return r
	}, name)
	if strings.TrimSpace(name) == "" {
		name = "レンタルAI"
	}
	return &worker{
		mgr: m, room: r, seat: seat, name: name, skill: skill,
		token: token, seatToken: seat.Token, onState: onState, ctx: ctx, cancel: cancel,
	}
}

// stop はワーカーを中断する。接続を閉じれば読み取りループが抜ける。
func (w *worker) stop() {
	w.cancel()
	w.mu.Lock()
	conn := w.conn
	w.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

func (w *worker) setState(state, msg string) {
	w.mgr.mu.Lock()
	current := w.mgr.workers[w.seat] == w
	w.mgr.mu.Unlock()
	if !current {
		return
	}
	if w.onState != nil {
		w.onState(state, msg)
	}
}

// dialURL は席専用の接続URLを組み立てる。seatのTokenは生成時に確定して以後変わらない。
func (w *worker) dialURL() string {
	sep := "?"
	if strings.Contains(w.mgr.wsURL, "?") {
		sep = "&"
	}
	return w.mgr.wsURL + sep + "room_id=" + w.room.ID + "&seat_token=" + w.seatToken
}

func (w *worker) run() {
	defer w.mgr.removeWorker(w.seat, w)
	// 1席の不具合で他の試合まで停止させない。
	defer func() {
		if v := recover(); v != nil {
			slog.Error("レンタルAIの処理中にpanicが発生しました", "room", w.room.ID, "error", v, "stack", string(debug.Stack()))
			w.setState("failed", "レンタルAIが内部エラーで停止しました")
		}
	}()
	if err := w.mgr.preflight(w.ctx, w.room.ID); err != nil {
		if w.ctx.Err() == nil {
			slog.Warn("レンタルAIの応答確認に失敗しました", "room", w.room.ID, "error", err)
			w.setState("failed", rentalErrorMessage(err))
		}
		return
	}
	header := http.Header{}
	header.Set("X-Rental-Token", w.token)
	dialer := websocket.Dialer{HandshakeTimeout: dialTimeout}
	conn, resp, err := dialer.DialContext(w.ctx, w.dialURL(), header)
	if err != nil {
		if w.ctx.Err() == nil {
			slog.Warn("レンタルAIの接続に失敗しました", "room", w.room.ID, "error", err)
			w.setState("failed", "レンタルAIを接続できませんでした")
		}
		return
	}
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	w.mu.Lock()
	w.conn = conn
	canceled := w.ctx.Err() != nil
	w.mu.Unlock()
	defer conn.Close()
	if canceled {
		return
	}

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			if w.ctx.Err() == nil {
				w.mu.Lock()
				done := w.finished
				w.mu.Unlock()
				if !done {
					w.setState("failed", "レンタルAIの接続が切れました")
				}
			}
			return
		}
		var p packetIn
		if err := json.Unmarshal(data, &p); err != nil {
			slog.Warn("不明なパケットを受信しました", "room", w.room.ID, "error", err)
			continue
		}
		w.handle(&p)
		if w.ctx.Err() != nil {
			return
		}
	}
}

// handle は1パケットを処理する。action系のみAPI呼び出しを行う。
// 応答を待つ間もサーバは順に処理を進めるため、ここでブロックしてよい。
func (w *worker) handle(p *packetIn) {
	switch p.Request {
	case "NAME":
		// 生存確認はローカルで即時応答する。AI呼び出しは行わない。
		w.send(w.name)
		if !w.isStarted() {
			w.setState("ready", "")
		}
		return
	case "FINISH":
		w.mu.Lock()
		w.finished = true
		w.mu.Unlock()
		w.mgr.budget.EndMatch(w.room.ID)
		w.setState("finished", "")
		return
	}

	w.observe(p)

	if p.Request == "INITIALIZE" {
		w.setState("playing", "")
	}
	if !actionRequests[p.Request] {
		return
	}
	w.act(p.Request)
}

// observe はパケットの内容を取り込む。panic してもロックが残らないよう defer で解放する。
func (w *worker) observe(p *packetIn) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if p.Request == "INITIALIZE" {
		w.history = nil
	}
	if p.Setting != nil {
		w.setting = *p.Setting
	}
	if p.Info != nil {
		w.info = *p.Info
		w.recordHistoryLocked(p.Info)
		for _, message := range p.Info.OwnerMessages {
			w.addAdviceLocked(message)
		}
		w.info.OwnerMessages = nil
	}
	if len(p.TalkHistory) > 0 {
		w.talks = append(w.talks, p.TalkHistory...)
	}
	if len(p.WhisperHistory) > 0 {
		w.whispers = append(w.whispers, p.WhisperHistory...)
	}
	if p.Request == "INITIALIZE" {
		w.started = true
	}
}

func (w *worker) isStarted() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.started
}

// send は応答本文をそのまま返す。
func (w *worker) send(text string) {
	w.mu.Lock()
	conn := w.conn
	w.mu.Unlock()
	if conn == nil {
		return
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(text)); err != nil {
		slog.Warn("レンタルAIの応答送信に失敗しました", "room", w.room.ID, "error", err)
	}
}

type decision struct {
	Text       string `json:"response"`
	Note       string `json:"note,omitempty"`
	Expression string `json:"expression,omitempty"`
}

func (d decision) encode() string {
	if d.Note == "" && d.Expression == "" && !strings.HasPrefix(strings.TrimSpace(d.Text), "{") {
		return d.Text
	}
	data, _ := json.Marshal(d)
	return string(data)
}

func (w *worker) act(request string) {
	d := w.decide(request)
	if d.Text != "" {
		w.send(d.encode())
	}
}

// WebSocketのレンタル席と対戦中の代打で期限・予算・対象検証を共通にする。
func (w *worker) decide(request string) decision {
	w.mu.Lock()
	setting := w.setting
	degraded := w.degraded
	remainSkip := w.info.RemainSkip
	remainLength := w.info.RemainLength
	w.mu.Unlock()

	actionMs := setting.Timeout.Action
	if actionMs <= 0 {
		actionMs = 30000
	}
	deadline := time.Now().Add(time.Duration(actionMs) * time.Millisecond)
	if !degraded {
		err := w.mgr.providerError()
		cached := err != nil
		var out *genOutput
		if err == nil {
			candidates := w.targets(request)
			if request == "ATTACK" && setting.AttackVote.AllowNoTarget {
				candidates = append(candidates, "None")
			}
			var input []reqMessage
			var sent adviceRange
			input, sent, err = buildPrompt(w, request)
			if err == nil {
				out, err = w.mgr.client.generate(w.ctx, input, schemaFor(request, candidates), deadline, w.reserveCall)
			}
			if err == nil {
				w.consumeAdvice(sent)
			}
		}
		if w.ctx.Err() != nil {
			return decision{}
		}
		w.mu.Lock()
		if err != nil {
			w.failures++
			var apiErr *APIError
			w.degraded = errors.Is(err, errBudget) || errors.As(err, &apiErr) && apiErr.permanent() || w.failures >= maxConsecFailures
		} else {
			w.failures = 0
		}
		degraded = w.degraded
		w.mu.Unlock()
		// 所有者通知はロックの外で行い、再接続・退室と競合しても停止しないようにする。
		if err == nil {
			w.setState("playing", "")
			if request == "TALK" || request == "WHISPER" {
				speech := validSpeech(out.speech, speechRulesFor(&setting, request, remainLength), remainSkip)
				note := out.note
				if speech != strings.TrimSpace(out.speech) && speech != "Over" {
					note = "発言が長かったため、文字数上限に合わせて短くしました。 " + note
				}
				return decision{Text: speech, Note: validNote(note), Expression: out.expression}
			} else {
				candidates := w.targets(request)
				target := strings.TrimSpace(out.target)
				// 候補外の応答は代替行動になるため、自分を選ばせない。
				if !slices.Contains(candidates, target) && len(candidates) > 0 && !(request == "ATTACK" && setting.AttackVote.AllowNoTarget && target == "None") {
					target = w.pickFallback(candidates)
				}
				return decision{Text: validTarget(target, candidates, request, &setting), Note: validNote(out.note)}
			}
		}
		// 共有済みの障害を記録し直すと、停止期限が延び続ける。
		if !cached {
			w.mgr.recordProviderError(err)
		}
		msg := rentalErrorMessage(err)
		state := "playing"
		if degraded {
			state = "degraded"
			msg += " この試合では発言を終了し、対象選択は自動の代替行動で進めます。"
		} else if request == "TALK" || request == "WHISPER" {
			msg += " 今回はスキップか短い定型発言で代替し、次の要求で再度応答を試みます。"
		} else {
			msg += " 今回の対象は自動で選び、次の要求で再度応答を試みます。"
		}
		w.setState(state, msg)
		slog.Warn("レンタルAIの生成に失敗しました", "room", w.room.ID, "request", request, "error", err)
	}

	// 代替応答。対象系は合法な候補からランダムに選ぶ。
	if request == "TALK" || request == "WHISPER" {
		// Overはその日の残り発言を失うため、固定した後だけ返す。
		if degraded {
			return decision{Text: "Over"}
		}
		return decision{Text: fallbackSpeech(speechRulesFor(&setting, request, remainLength), remainSkip)}
	}
	cands := w.targets(request)
	if len(cands) == 0 {
		return decision{Text: "None"}
	}
	return decision{Text: w.pickFallback(cands)}
}

// pickFallback は代替の対象を選ぶ。自己投票が許可されていても、他に候補があれば自分は選ばない。
func (w *worker) pickFallback(candidates []string) string {
	w.mu.Lock()
	self := agentName(w.info.Agent)
	w.mu.Unlock()
	others := slices.DeleteFunc(slices.Clone(candidates), func(name string) bool { return name == self })
	if len(others) > 0 {
		candidates = others
	}
	return candidates[rand.Intn(len(candidates))]
}

// reserveCall は再試行も含めて席ごとの回数と共有予算を消費する。
func (w *worker) reserveCall(cost float64) (func(usage), error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.calls >= maxCallsPerSeat {
		return nil, errBudget
	}
	settle, err := w.mgr.budget.Reserve(w.room.ID, cost)
	if err != nil {
		return nil, err
	}
	w.calls++
	return settle, nil
}

// targets は要求種別に応じた合法な対象候補を返す。infoのstatus_mapから生存者を取る。
func (w *worker) targets(request string) []string {
	w.mu.Lock()
	info := w.info
	setting := w.setting
	w.mu.Unlock()
	self := agentName(info.Agent)
	alive := make([]string, 0, len(info.StatusMap))
	for name, st := range info.StatusMap {
		if st == "ALIVE" {
			alive = append(alive, name)
		}
	}
	sort.Strings(alive)
	out := make([]string, 0, len(alive))
	for _, name := range alive {
		switch request {
		case "VOTE":
			if !setting.Vote.AllowSelfVote && name == self {
				continue
			}
		case "ATTACK":
			if !setting.AttackVote.AllowSelfVote && name == self {
				continue
			}
			// 仲間の人狼を襲撃対象にしない（role_mapには自分の仲間だけ含まれる）。
			if info.RoleMap[name] == "WEREWOLF" {
				continue
			}
		case "DIVINE", "GUARD":
			// 自分自身は占い・護衛の対象にできない。
			if name == self {
				continue
			}
		}
		out = append(out, name)
	}
	return out
}

func agentName(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

// validTarget は対象選択を合法な候補に丸める。enumに無い値は候補から選び直す。
func validTarget(s string, candidates []string, request string, setting *settingIn) string {
	s = strings.TrimSpace(s)
	if request == "ATTACK" && setting.AttackVote.AllowNoTarget && s == "None" {
		return "None"
	}
	for _, c := range candidates {
		if c == s {
			return s
		}
	}
	if len(candidates) == 0 {
		return "None"
	}
	return candidates[rand.Intn(len(candidates))]
}

// validNote は所有者向けメモの長さを丸める。noteはゲームへの応答ではない。
func validNote(s string) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) > 300 {
		s = string(runes[:300]) + "…"
	}
	return s
}
