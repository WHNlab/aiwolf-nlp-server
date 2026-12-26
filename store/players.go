package store

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

var ErrPlayerAuth = errors.New("無効なコードまたはキーです")

const (
	devicePrefix   = "player_"
	recoveryPrefix = "restore_"
	readerPrefix   = "stats_"
	maxDevices     = 8
)

// Players は単一のサーバーから扱う。閲覧だけの訪問者にはファイルを作らない。
type Players struct {
	dir string
	mu  sync.Mutex
}

func NewPlayers(dir string) (*Players, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return &Players{dir: dir}, nil
}

type Stats struct {
	Wins        int      `json:"wins"`
	Losses      int      `json:"losses"`
	Substituted int      `json:"substituted"`
	Games       int      `json:"games"`
	WinRate     *float64 `json:"win_rate"`
}

type Profile struct {
	Stats
	HasRecovery bool `json:"has_recovery"`
	HasStatsKey bool `json:"has_stats_key"`
}

type playerRecord struct {
	Devices     []string `json:"devices"`
	Recovery    string   `json:"recovery,omitempty"`
	Reader      string   `json:"reader,omitempty"`
	Wins        int      `json:"wins"`
	Losses      int      `json:"losses"`
	Substituted int      `json:"substituted"`
}

func (r playerRecord) stats() Stats {
	s := Stats{Wins: r.Wins, Losses: r.Losses, Games: r.Wins + r.Losses, Substituted: r.Substituted}
	if s.Games > 0 {
		percent := math.Round(1000*float64(s.Wins)/float64(s.Games)) / 10
		s.WinRate = &percent
	}
	return s
}

// PlayerRef に生のCookieを持たせず、対戦終了まで席に結び付ける。
type PlayerRef struct {
	id     string
	digest string
}

func (r PlayerRef) Valid() bool               { return r.id != "" }
func (r PlayerRef) Same(other PlayerRef) bool { return r.Valid() && r.id == other.id }

func nonce() string {
	b := make([]byte, 20)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func newCredential(prefix, id string) string {
	return prefix + id + "." + nonce()
}

func NewDevice() string { return newCredential(devicePrefix, nonce()) }

func credential(value, prefix string) PlayerRef {
	tail, ok := strings.CutPrefix(value, prefix)
	id, secret, found := strings.Cut(tail, ".")
	if !ok || !found || len(id) != 40 || len(secret) != 40 {
		return PlayerRef{}
	}
	if _, err := hex.DecodeString(id + secret); err != nil {
		return PlayerRef{}
	}
	sum := sha256.Sum256([]byte(value))
	return PlayerRef{id: id, digest: hex.EncodeToString(sum[:])}
}

// Device はサーバーが発行済みのセッションに使う。未確認のCookieは Resume で照合する。
func Device(token string) PlayerRef { return credential(token, devicePrefix) }

func (p *Players) path(ref PlayerRef) string { return filepath.Join(p.dir, ref.id+".json") }

func (p *Players) load(ref PlayerRef) (playerRecord, error) {
	var r playerRecord
	if !ref.Valid() {
		return r, ErrPlayerAuth
	}
	data, err := os.ReadFile(p.path(ref))
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal(data, &r); err != nil {
		return r, err
	}
	if len(r.Devices) == 0 || r.Wins < 0 || r.Losses < 0 || r.Substituted < 0 {
		return r, errors.New("戦績の保存形式が不正です")
	}
	return r, nil
}

func matches(digest string, ref PlayerRef) bool {
	return ref.Valid() && subtle.ConstantTimeCompare([]byte(digest), []byte(ref.digest)) == 1
}

func (p *Players) owner(ref PlayerRef, allowNew bool) (playerRecord, error) {
	r, err := p.load(ref)
	if errors.Is(err, os.ErrNotExist) && allowNew {
		return playerRecord{Devices: []string{ref.digest}}, nil
	}
	if err != nil {
		return r, err
	}
	for _, device := range r.Devices {
		if matches(device, ref) {
			return r, nil
		}
	}
	return r, ErrPlayerAuth
}

func (p *Players) save(ref PlayerRef, r playerRecord) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return saveAtomic(p.path(ref), ".player-*", data, 0700, 0600)
}

// 保存先の障害を未登録端末と取り違えてCookieを上書きしない。
func (p *Players) Resume(token string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, err := p.owner(Device(token), false)
	if errors.Is(err, os.ErrNotExist) {
		return ErrPlayerAuth
	}
	return err
}

func (p *Players) Profile(ref PlayerRef) (Profile, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, err := p.owner(ref, true)
	if err != nil {
		return Profile{}, err
	}
	return Profile{Stats: r.stats(), HasRecovery: r.Recovery != "", HasStatsKey: r.Reader != ""}, nil
}

func (p *Players) Record(ref PlayerRef, won, substituted bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, err := p.owner(ref, true)
	if err != nil {
		return err
	}
	switch {
	case substituted:
		r.Substituted++
	case won:
		r.Wins++
	default:
		r.Losses++
	}
	return p.save(ref, r)
}

// 復旧用とAIの閲覧用を別々に更新し、発行した値は一度だけ返す。
func (p *Players) IssueRecovery(ref PlayerRef) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, err := p.owner(ref, true)
	if err != nil {
		return "", err
	}
	key := newCredential(recoveryPrefix, ref.id)
	r.Recovery = credential(key, recoveryPrefix).digest
	if err := p.save(ref, r); err != nil {
		return "", err
	}
	return key, nil
}

func (p *Players) SetReader(ref PlayerRef, enabled bool) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, err := p.owner(ref, true)
	if err != nil {
		return "", err
	}
	key := ""
	if enabled {
		key = newCredential(readerPrefix, ref.id)
	}
	r.Reader = credential(key, readerPrefix).digest
	if err := p.save(ref, r); err != nil {
		return "", err
	}
	return key, nil
}

func (p *Players) Read(key string) (Stats, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ref := credential(key, readerPrefix)
	r, err := p.load(ref)
	if err != nil || !matches(r.Reader, ref) {
		return Stats{}, ErrPlayerAuth
	}
	return r.stats(), nil
}

// 復旧コードは一度だけ使える。新端末には別のCookieを発行し、元の席の操作権を移さない。
func (p *Players) Restore(code string) (token, replacement string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ref := credential(code, recoveryPrefix)
	r, err := p.load(ref)
	if err != nil || !matches(r.Recovery, ref) {
		return "", "", ErrPlayerAuth
	}
	token = newCredential(devicePrefix, ref.id)
	replacement = newCredential(recoveryPrefix, ref.id)
	r.Recovery = credential(replacement, recoveryPrefix).digest
	r.Devices = append(r.Devices, Device(token).digest)
	if len(r.Devices) > maxDevices {
		r.Devices = slices.Delete(r.Devices, 0, len(r.Devices)-maxDevices)
	}
	if err := p.save(ref, r); err != nil {
		return "", "", err
	}
	return token, replacement, nil
}
