package room

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/logic"
	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/store"
)

// Status は部屋のライフサイクル。
type Status string

const (
	StatusWaiting  Status = "waiting"
	StatusStarting Status = "starting"
	StatusRunning  Status = "running"
	StatusFinished Status = "finished"
	StatusAborted  Status = "aborted"
	StatusClosed   Status = "closed"
)

// ViewMode はWeb閲覧者に見せる情報量。
type ViewMode string

const (
	ViewPublic     ViewMode = "public"
	ViewAgent      ViewMode = "agent"
	ViewOmniscient ViewMode = "omniscient"
)

var (
	ErrRoomNotFound      = errors.New("部屋が見つかりません")
	ErrInvalidInput      = errors.New("入力が不正です")
	ErrNameRequired      = errors.New("名前を入力してください")
	ErrNameTooLong       = errors.New("名前が長すぎます")
	ErrRoomNameTooLong   = errors.New("ルーム名が長すぎます")
	ErrRoomFull          = errors.New("参加枠が埋まっています")
	ErrAlreadyStarted    = errors.New("ゲームは既に開始されています")
	ErrNotRunning        = errors.New("ゲームが進行中ではありません")
	ErrReplayUnavailable = errors.New("対戦記録を読み込めません。時間をおいて再試行してください")
	ErrDuplicatePlayer   = errors.New("同じ戦績の別の端末がすでに参加しています")
	ErrNotReady          = errors.New("まだ開始できません")
	ErrNotHost           = errors.New("ホストのみ実行できます")
	ErrNotAllowed        = errors.New("権限がありません")
	ErrInvalidPhrase     = errors.New("キーフレーズを確認してください")
	ErrInvalidToken      = errors.New("招待トークンが無効です")
	ErrSeatNotClaimable  = errors.New("この席は利用できません")
	ErrRentalUnavailable = errors.New("レンタルAIは現在利用できません")
	ErrRentalSlots       = errors.New("レンタルAIの空き枠が足りません。作成するAIの数を減らしてください")
	ErrRentalInUse       = errors.New("レンタルAIを利用中のルームがすでにあります")
	ErrSkillTooLong      = errors.New("カスタムSKILLは200文字以内で入力してください")

	ErrRoomExpired              = errors.New("開始期限が切れたためルームを閉じました")
	ErrRentalReservationExpired = errors.New("このルームのレンタルAI予約期限が切れています。新しいルームを作成してください")
	ErrTooManyRooms             = errors.New("ルーム数が上限に達しています。しばらく待ってから作成してください")
	ErrTooManyUserRooms         = errors.New("作成できるルーム数の上限に達しています。不要なルームを閉じてから作成してください")
	ErrAdviceRateLimited        = errors.New("助言の送信が多すぎます。1分ほど待ってから送ってください")
	ErrAdviceLimit              = errors.New("この試合で送れる助言の上限に達しました")
)

const (
	MaxRentalSlots   = 3
	maxUserNameLen   = 24
	maxRoomNameLen   = 48
	maxConsultLen    = 1000
	maxSkillLen      = 200 // Unicodeコードポイントで数える。性格・戦略の希望で、秘密ではない
	maxRentalPerUser = 1
)

// Seat はAIが座る席。SeatContext経由で接続と結びつく。
type Seat struct {
	ID          string
	UserID      string // 席を予約した人間。観戦のみの部屋では空でもよい
	ManagedBy   string // 部屋主が追加したレンタル席。役職などの閲覧権は付与しない
	UserName    string
	Team        string // AIがNAME応答で名乗ったチーム名
	Original    string
	GameName    string // ゲーム開始後に割り当てられた表示名
	Token       string // AI接続用の秘密トークン
	KeyPhrase   string // 旧クライアントとの互換用。Webでは席に紐づくセッションで視点を決める
	Inbox       *model.OwnerInbox
	Connected   bool
	Claimed     bool // 旧キーフレーズAPIとの互換用
	AgentIdx    int  // ゲーム開始後のidx。未割当は0
	Alive       bool
	Role        string // ゲーム開始後の役職（投影用）
	Expression  string
	photo       []byte
	photoID     string
	player      store.PlayerRef
	statsFailed bool
	Substitute  string
	responder   model.Responder
	// レンタルAI用のメタ情報。Source=="rental" の席は内部ワーカーが接続する。
	Source        string // "external"（既定）または "rental"
	RentalName    string // ユーザーが付けたAI名
	RentalSkill   string // カスタムSKILL（性格・戦略の希望。秘密情報ではない）
	RentalState   string // preparing / ready / playing / degraded / finished / failed
	RentalError   string // 所有者向けの簡潔な失敗理由
	InternalToken string // 内部ワーカー専用トークン。外部接続を拒否するための第二キー

	god         bool
	deathSeq    int
	adviceTimes []time.Time // 直近の助言送信時刻（頻度制限用）
	adviceCount int         // この試合で送った助言の件数
}

// Member はルームへ入室した人間の記録。
type Member struct {
	UserID string
	Name   string
	IsHost bool
	SeatID string // 観戦者は空
	Joined time.Time
}

// Event はルームの時系列ログ。閲覧者ごとにフィルタして返す。
type Event struct {
	Seq        int       `json:"seq"`
	Type       string    `json:"type"`
	Day        int       `json:"day"`
	FromIdx    *int      `json:"from_idx,omitempty"`
	ToIdx      *int      `json:"to_idx,omitempty"`
	Text       string    `json:"text,omitempty"`
	Expression string    `json:"expression,omitempty"`
	Guarded    *bool     `json:"guarded,omitempty"`
	Result     string    `json:"result,omitempty"`
	Team       string    `json:"team,omitempty"`
	CreatedAt  time.Time `json:"at"`
	RevealNext bool      `json:"-"` // 翌日以降に公開（投票公開設定のとき）
	// nil は制限なし、空配列は該当者なし（神視点と終了後だけ）。
	OnlyIdx  []int  `json:"-"` // 指定idxの席所有者のみ（死亡までの情報）
	RoleOnly string `json:"-"` // 指定役職の席所有者のみ（死亡までの情報）
	Private  bool   `json:"-"` // 終了後も公開しない（個別相談）
	// 投票非公開の設定では、死亡して神視点になった所有者にも終了まで見せない。
	HiddenUntilEnd bool `json:"-"`
	// 護衛成功はAIも知り得ないため、神視点以外には viewOf で「襲撃なし」に置き換える。
	TargetSecret bool `json:"-"`
}

type subscriber struct {
	ch      chan json.RawMessage
	session *Session
}

type publicTurnProgress struct {
	TurnID     string     `json:"turn_id"`
	AgentIdx   int        `json:"agent_idx"`
	State      string     `json:"state"`
	DeadlineAt *time.Time `json:"deadline_at"`
}

// Room は1部屋1ゲームの状態を保持する。
// ルームの状態は r.mu、購読者一覧とセッションは Manager.mu が守る。
// ロック順は常に Manager.mu → Room.mu。
type Room struct {
	mu               sync.Mutex
	ID               string
	Name             string
	Config           model.Config
	AgentCnt         int
	Public           bool
	Status           Status
	AbortMsg         string
	WinSide          string
	HostID           string
	Members          map[string]*Member
	Seats            []*Seat
	Events           []*Event
	seq              int
	day              int
	phase            model.PublicPhase
	progressRevision uint64
	activePublicTurn *publicTurnProgress
	gameID           string
	startedAt        time.Time
	createdAt        time.Time
	finishedAt       time.Time
	closedAt         time.Time
	rentalDeadline   time.Time // 最初のレンタル予約で決め、席の取り直しでは延ばさない
	archived         bool
	archivedMode     string
	archivedRoles    map[string]int
	// 対戦記録のイベント本文は閲覧時にだけ読み込み、起動後は概要だけを保持する。
	eventsLazy bool
	subs       map[int]*subscriber
	nextSub    int
	settings   *model.Setting
	game       *logic.Game
	manager    *Manager
}

// Session はブラウザのCookieに対応する。UserIDはルーム横断で安定させる。
type Session struct {
	Token   string
	UserID  string
	Created time.Time

	// 表示名は入室と閲覧が別のロックで行うため、専用のロックで守る。
	nameMu sync.RWMutex
	name   string

	lastSeen time.Time
}

func (s *Session) Name() string {
	s.nameMu.RLock()
	defer s.nameMu.RUnlock()
	return s.name
}

func (s *Session) setName(name string) {
	s.nameMu.Lock()
	defer s.nameMu.Unlock()
	s.name = name
}

// sortedSeats は席順をID順に安定化する。呼び出し側が r.mu を持つ。
func (r *Room) sortedSeats() []*Seat {
	seats := make([]*Seat, len(r.Seats))
	copy(seats, r.Seats)
	sort.Slice(seats, func(i, j int) bool { return seats[i].ID < seats[j].ID })
	return seats
}

func (r *Room) seatByUser(userID string) *Seat {
	for _, s := range r.Seats {
		if s.UserID == userID {
			return s
		}
	}
	return nil
}

func (r *Room) seatByIdx(idx int) *Seat {
	for _, s := range r.Seats {
		if s.AgentIdx == idx {
			return s
		}
	}
	return nil
}

func (r *Room) connectedCount() int {
	n := 0
	for _, s := range r.Seats {
		if s.Connected {
			n++
		}
	}
	return n
}

// appendEvent は r.mu 保持中に呼ぶ。
func (r *Room) appendEvent(e *Event) {
	r.seq++
	e.Seq = r.seq
	e.CreatedAt = time.Now()
	r.Events = append(r.Events, e)
}

// viewModeOf は閲覧者の現在の視点を決める。r.mu 保持中に呼ぶ。
// 終了・中断後は全員が神視点（ゲーム内情報の解禁）。進行中は死亡した所有者が選択した場合だけ神視点。
func (r *Room) viewModeOf(sess *Session) ViewMode {
	if r.Status == StatusFinished || r.Status == StatusAborted {
		return ViewOmniscient
	}
	if sess == nil {
		return ViewPublic
	}
	seat := r.seatByUser(sess.UserID)
	if seat == nil || r.Status == StatusWaiting || r.Status == StatusStarting {
		return ViewPublic
	}
	if r.Status == StatusRunning && !seat.Alive && seat.god {
		return ViewOmniscient
	}
	return ViewAgent
}

// canSee はイベントをこの視点で見せられるか判定する。r.mu 保持中に呼ぶ。
func (r *Room) canSee(e *Event, sess *Session) bool {
	if e.Private {
		// 個別相談は当事者のみ。OnlyIdx に所有者の agent idx を入れている。
		if sess == nil {
			return false
		}
		seat := r.seatByUser(sess.UserID)
		if seat == nil {
			return false
		}
		return contains(e.OnlyIdx, seat.AgentIdx) && (seat.knew(e) || r.viewModeOf(sess) == ViewOmniscient)
	}
	if e.HiddenUntilEnd {
		return r.Status == StatusFinished || r.Status == StatusAborted
	}
	if r.viewModeOf(sess) == ViewOmniscient {
		return true
	}
	if e.OnlyIdx != nil {
		if sess == nil {
			return false
		}
		seat := r.seatByUser(sess.UserID)
		if seat == nil || !seat.knew(e) {
			return false
		}
		return contains(e.OnlyIdx, seat.AgentIdx)
	}
	if e.RoleOnly != "" {
		if sess == nil {
			return false
		}
		seat := r.seatByUser(sess.UserID)
		if seat == nil || seat.Role != e.RoleOnly || !seat.knew(e) {
			return false
		}
		return true
	}
	if e.RevealNext && r.day <= e.Day {
		return false
	}
	return true
}

// viewOf は閲覧者へ渡す内容を返す。別イベントに分けると seq の欠番で護衛成功が分かるため、同じ1件を置き換える。
// r.mu 保持中に呼ぶ。
func (r *Room) viewOf(e *Event, sess *Session) *Event {
	if !e.TargetSecret || r.viewModeOf(sess) == ViewOmniscient {
		return e
	}
	masked := *e
	guarded := false
	masked.ToIdx, masked.Guarded, masked.Text = nil, &guarded, "襲撃なし"
	return &masked
}

func contains(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Project は閲覧者向けの部屋状態を組み立てる。
func (r *Room) Project(sess *Session) map[string]any {
	return r.project(sess, false)
}

// 視点切替との競合で公開情報と個別情報が異なる視点にならないよう、同じロックで取得する。
func (r *Room) ProjectWithPrivate(sess *Session) map[string]any {
	return r.project(sess, true)
}

func (r *Room) project(sess *Session, private bool) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	mode := r.viewModeOf(sess)
	isHost := sess != nil && sess.UserID == r.HostID
	claimable := false
	canConsult := false
	mySeatID := ""
	if sess != nil {
		if seat := r.seatByUser(sess.UserID); seat != nil {
			mySeatID = seat.ID
			canConsult = r.Status == StatusRunning && seat.Alive && seat.Substitute == ""
		}
	}
	seats := make([]map[string]any, 0, len(r.Seats))
	for _, s := range r.sortedSeats() {
		entry := map[string]any{
			"seat_id":    s.ID,
			"user_name":  s.UserName,
			"connected":  s.Connected,
			"claimed":    s.Claimed || (r.Status == StatusRunning && (s.UserID != "" || s.ManagedBy != "")),
			"alive":      s.Alive,
			"agent_idx":  s.AgentIdx,
			"is_mine":    sess != nil && s.UserID == sess.UserID,
			"is_managed": sess != nil && s.ManagedBy == sess.UserID,
			"source":     s.Source,
		}
		// 公開中に交代した時刻を漏らすと、夜の行動から役職を推測できてしまう。
		if s.Substitute != "" && (r.Status != StatusRunning || sess != nil && s.UserID == sess.UserID) {
			entry["substitute"] = s.Substitute
		}
		if sess != nil && sess.UserID == s.UserID && s.statsFailed {
			entry["stats_failed"] = true
		}
		if s.Expression != "" {
			entry["expression"] = s.Expression
		}
		if s.photoID != "" {
			entry["avatar_url"] = "/api/v1/rooms/" + r.ID + "/avatars/" + s.ID + "/" + s.photoID
		}
		if s.Source == "rental" {
			entry["rental_name"] = s.RentalName
			entry["rental_state"] = s.RentalState
			// 夜の応答失敗から役職を推測できないよう、実行中の詳細は所有者にだけ返す。
			if (r.Status == StatusStarting || r.Status == StatusRunning) && (sess == nil || s.UserID != sess.UserID) {
				entry["rental_state"] = "playing"
			}
			if sess != nil && (s.UserID == sess.UserID || (r.Status == StatusWaiting && s.ManagedBy == sess.UserID)) {
				entry["rental_skill"] = s.RentalSkill
				entry["rental_error"] = s.RentalError
			}
			if sess != nil && s.UserID == sess.UserID {
				// レンタルAIは外部エージェントがいないため、キーフレーズを所有者へ直接見せる。
				entry["key_phrase"] = s.KeyPhrase
			}
		}
		if s.Connected {
			entry["team_name"] = s.Team
			entry["game_name"] = s.GameName
		}
		if mode == ViewOmniscient || (sess != nil && s.UserID == sess.UserID && r.Status == StatusRunning && s.Role != "") {
			entry["role"] = s.Role
		} else {
			entry["role"] = "非公開"
		}
		seats = append(seats, entry)
	}
	participants, open := r.occupancy()
	out := map[string]any{
		"host_name":    r.hostName(),
		"participants": participants,
		"open_seats":   open,
		"room_id":      r.ID,
		"name":         r.Name,
		"status":       string(r.Status),
		"mode":         r.modeName(),
		"is_public":    r.Public,
		"agent_count":  r.AgentCnt,
		"connected":    r.connectedCount(),
		"day":          r.day,
		"win_side":     r.WinSide,
		"abort_reason": r.AbortMsg,
		"created_at":   r.createdAt,
		"finished_at":  r.finishedAt,
		"roles":        r.roleMap(),
		"seats":        seats,
		"server_time":  time.Now(),
		"cursor":       r.seq,
		"progress": map[string]any{
			"phase":              string(r.phase),
			"revision":           r.progressRevision,
			"active_public_turn": r.activePublicTurn,
		},
		"viewer": r.viewerMap(sess, isHost, mode, claimable, canConsult, mySeatID),
	}
	if r.Status == StatusWaiting {
		out["waiting_deadline"] = r.deadlineLocked()
		if r.manager != nil {
			out["server_time"] = r.manager.clock()
		}
	}
	if private {
		out["private_agent"] = r.privateViewLocked(sess)
	}
	return out
}

func (r *Room) hostName() string {
	if host := r.Members[r.HostID]; host != nil {
		return host.Name
	}
	return ""
}

func (r *Room) occupancy() (participants, open int) {
	for _, seat := range r.Seats {
		if seat.UserID != "" || seat.ManagedBy != "" || seat.Connected {
			participants++
		} else if r.Status == StatusWaiting {
			open++
		}
	}
	return
}

func (r *Room) viewerMap(sess *Session, isHost bool, mode ViewMode, claimable, canConsult bool, mySeatID string) map[string]any {
	v := map[string]any{
		"perspective":            "player",
		"can_switch_perspective": false,
		"is_host":                isHost,
		"view_mode":              string(mode),
		"own_seat":               mySeatID,
		"joined":                 sess != nil && r.Members[sess.UserID] != nil,
		"can_start":              isHost && r.Status == StatusWaiting && r.connectedCount() == r.AgentCnt,
		"can_claim":              claimable,
		"can_consult":            canConsult,
		"user_id":                "",
		"user_name":              "",
	}
	if sess != nil {
		if seat := r.seatByUser(sess.UserID); seat != nil {
			if seat.god {
				v["perspective"] = "god"
			}
			v["can_switch_perspective"] = r.Status == StatusRunning && !seat.Alive
		}
		v["user_id"] = sess.UserID
		if member := r.Members[sess.UserID]; member != nil {
			v["user_name"] = member.Name
		} else {
			v["user_name"] = sess.Name()
		}
	}
	return v
}

func (r *Room) roleMap() map[string]int {
	out := make(map[string]int)
	if r.archivedRoles != nil {
		for k, v := range r.archivedRoles {
			out[k] = v
		}
		return out
	}
	if roles, ok := r.Config.Logic.Roles[r.AgentCnt]; ok {
		for k, v := range roles {
			out[k] = v
		}
	}
	return out
}

// seatGameName は席のゲーム内表示名を返す。r.mu 保持中に呼ぶ。
func (r *Room) seatGameName(idx int) string {
	if s := r.seatByIdx(idx); s != nil && s.GameName != "" {
		return s.GameName
	}
	return ""
}

// PrivateView は自分のAIが知っている情報（役職・占い・霊媒・仲間）。
func (r *Room) PrivateView(sess *Session) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.privateViewLocked(sess)
}

func (r *Room) privateViewLocked(sess *Session) map[string]any {
	if sess == nil {
		return nil
	}
	seat := r.seatByUser(sess.UserID)
	if seat == nil || r.Status == StatusWaiting || r.Status == StatusStarting {
		return nil
	}
	if err := r.ensureEventsLocked(); err != nil {
		return nil
	}
	out := map[string]any{
		"agent_idx": seat.AgentIdx,
		"role":      seat.Role,
		"alive":     seat.Alive,
	}
	know := map[string]any{}
	role := model.RoleFromString(seat.Role)
	mode := r.viewModeOf(sess)
	if role == model.R_WEREWOLF {
		mates := []string{}
		for _, s := range r.sortedSeats() {
			if s.Role == "WEREWOLF" && s.AgentIdx != seat.AgentIdx {
				mates = append(mates, seatDisplayName(s))
			}
		}
		know["allies"] = mates
	}
	if role == model.R_SEER {
		know["divine_results"] = r.judgeResults("divine_result", seat)
	}
	if role == model.R_MEDIUM {
		know["medium_results"] = r.judgeResults("medium_result", seat)
	}
	if mode == ViewOmniscient {
		seats := r.sortedSeats()
		sort.Slice(seats, func(i, j int) bool { return seats[i].AgentIdx < seats[j].AgentIdx })
		roles := make([]map[string]any, 0, len(seats))
		for _, s := range seats {
			roles = append(roles, map[string]any{"agent_idx": s.AgentIdx, "name": seatDisplayName(s), "role": s.Role, "alive": s.Alive})
		}
		out["god_roles"] = roles
	}
	out["advice"] = map[string]int{"sent": seat.adviceCount, "delivered": seat.adviceCount - seat.Inbox.Pending(), "remaining": maxAdvicePerGame - seat.adviceCount}
	out["knowledge"] = know
	return out
}

func seatDisplayName(s *Seat) string {
	if s.GameName != "" {
		return s.GameName
	}
	if s.Team != "" {
		return s.Team
	}
	return s.UserName
}

// modeName は通信方式の表示名を返す。
func (r *Room) modeName() string {
	if r.archivedMode != "" {
		return r.archivedMode
	}
	if r.Config.Game.Talk.Duration != nil || r.Config.Game.Whisper.Duration != nil {
		return "freeform"
	}
	return "turn"
}

// judgeResults は本人宛ての占い・霊媒結果を読みやすい形で返す。r.mu 保持中に呼ぶ。
func (r *Room) judgeResults(kind string, seat *Seat) []map[string]any {
	results := []map[string]any{}
	for _, e := range r.Events {
		if e.Type != kind || !contains(e.OnlyIdx, seat.AgentIdx) || !seat.knew(e) {
			continue
		}
		entry := map[string]any{"day": e.Day, "result": e.Result}
		if e.ToIdx != nil {
			entry["target"] = r.seatGameName(*e.ToIdx)
		}
		results = append(results, entry)
	}
	return results
}

// InviteFor は呼び出し者の席にAIを接続するための情報を返す。
// 席を持たない閲覧者には nil を返す。トークンは接続に必要な秘密情報。
func (r *Room) InviteFor(sess *Session, wsBase, webOrigin string) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sess == nil {
		return nil
	}
	seat := r.seatByUser(sess.UserID)
	if seat == nil {
		return nil
	}
	if seat.Source == "rental" || seat.Substitute != "" || r.Status != StatusWaiting {
		// レンタル席はサーバ内ワーカーが制御するため、接続情報は提供しない。
		return nil
	}
	viewerURL := webOrigin + "/#/rooms/" + r.ID
	url := wsBase + "?room_id=" + r.ID + "&seat_token=" + seat.Token
	mode := r.modeName()
	config, _ := json.MarshalIndent(map[string]any{"ws_url": url, "room_id": r.ID, "mode": mode, "viewer_url": viewerURL}, "", "  ")
	guide := "人狼参加キットを展開し、SKILL.mdの手順で参加してください。追加のLLM APIキーは不要です。\n" +
		"以下をinvite.jsonとして保存してください（この席の所有者とAIだけで扱う秘密情報です）。\n" + string(config) + "\n\n" +
		"CLIの--nameに1〜6文字のBot名（チーム名）を指定して接続し、ホストの開始を待ってください。この名前が試合にも表示されます。\n" +
		"試合中は無通知でも停止せずnextを続けてください。試合開始前の待機中だけ、同じ--sessionでnext --wait 15を実行します。通知がなければ最大15秒でwaiting・空のeventsが返ります。その場合だけ5秒sleepして再実行し、最大3回（合計60秒）で打ち切って私に知らせてください。接続プロセスは切らず、LLMの操作を止めます。\n" +
		"私が再開を指示したら、同じ--sessionでresumeを1回実行して未読通知とpendingを確認してください。connectを再実行しないでください。action_requiredならpending.remaining_seconds以内にactし、expiredなら再送しないでください。\n" +
		"CLIのローカル制御から25秒応答がなければエラーとして止まり、私に知らせてください。\n" +
		"CLIがNAME応答と接続維持を行います。接続プログラムを自作する必要はありません。\n"
	if mode != "turn" {
		guide = "この部屋はグループチャット方式です。参加キット初版はターン制専用のため利用できません。対応するエージェントを接続してください。\n接続先: " + url
	}
	guide = "接続後、依頼者には人間向けの観戦URL " + viewerURL + " だけを知らせてください。接続情報を公開しないでください。\n" + guide
	return map[string]any{
		"room_id":    r.ID,
		"viewer_url": viewerURL,
		"seat_id":    seat.ID,
		"ws_url":     url,
		"mode":       mode,
		"seat_token": seat.Token,
		"guide_text": guide,
		"status":     string(r.Status),
	}
}

// AgentSeat は招待の発行・引き換え時に所有権を確認する。観戦情報は渡さない。
func (r *Room) AgentSeat(sess *Session) (token string, rules map[string]any, waiting bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sess == nil || (r.Status != StatusWaiting && r.Status != StatusStarting && r.Status != StatusRunning) {
		return "", nil, false
	}
	seat := r.seatByUser(sess.UserID)
	if seat == nil || seat.Source == "rental" || seat.Substitute != "" {
		return "", nil, false
	}
	return seat.Token, map[string]any{"mode": r.modeName(), "agent_count": r.AgentCnt, "role_num_map": r.roleMap()}, r.Status == StatusWaiting
}

// 死亡直前の最後のseqを保存し、翌朝の状態通知で境界を進めない。
func (s *Seat) die(seq int) {
	if s.Alive {
		s.Alive = false
		s.deathSeq = seq
	}
}

func (s *Seat) knew(e *Event) bool { return s.Alive || e.Seq <= s.deathSeq }

func (m *Manager) SetPerspective(r *Room, sess *Session, mode string) error {
	if mode != "player" && mode != "god" {
		return ErrInvalidInput
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Status != StatusRunning {
		return ErrNotRunning
	}
	if sess == nil {
		return ErrNotAllowed
	}
	seat := r.seatByUser(sess.UserID)
	if seat == nil || seat.Alive {
		return ErrNotAllowed
	}
	seat.god = mode == "god"
	m.broadcastLocked(r)
	return nil
}
