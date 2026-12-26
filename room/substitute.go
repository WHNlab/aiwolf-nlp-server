package room

import (
	"encoding/json"
	"log/slog"
	"math/rand/v2"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

// 開始時の接続を維持できなくなった席は、同じ役職・生死・行動順のまま制御だけを切り替える。
type substituteDriver interface {
	AcquireSubstitute(*Room, *Seat) func([]byte) string
	EndMatch(string)
}

func (m *Manager) takeOver(r *Room, seat *Seat) model.Responder {
	r.mu.Lock()
	defer r.mu.Unlock()
	return m.takeOverLocked(r, seat)
}

func (m *Manager) takeOverLocked(r *Room, seat *Seat) model.Responder {
	if seat.responder != nil {
		return seat.responder
	}
	// 死亡後の切断や終了通知の失敗は交代として記録しない。対戦はそのまま続ける。
	if r.Status != StatusRunning || !seat.Alive || r.phase == model.PublicPhaseFinished {
		return localAction
	}
	seat.Substitute = "local"
	seat.responder = localAction
	// レンタル自体の障害では同じ席の予算を新しいワーカーで使い直さない。
	if seat.Source == "rental" {
		if d := m.rentalDriver(); d != nil {
			d.Detach(seat)
		}
	} else if d, ok := m.rentalDriver().(substituteDriver); ok {
		if answer := d.AcquireSubstitute(r, seat); answer != nil {
			seat.Substitute = "rental"
			seat.responder = rentalResponder(r.settings, answer)
		}
	}
	m.seatTokens.Delete(seat.Token)
	if seat.Inbox != nil {
		seat.Inbox.Drain()
	}
	m.broadcastLocked(r)
	slog.Info("代打に制御を引き継ぎました", "room", r.ID, "seat", seat.ID, "type", seat.Substitute)
	return seat.responder
}

// 接続用の秘密や人間の助言は渡さず、この席が見られるゲーム情報だけを通常の通信形式にする。
func rentalResponder(settings *model.Setting, answer func([]byte) string) model.Responder {
	return func(packet model.Packet) (text string) {
		defer func() {
			if recover() != nil {
				slog.Error("代打の処理に失敗したため自動行動に切り替えます")
				text = localAction(packet)
			}
		}()
		info := *packet.Info
		info.KeyPhrase, info.OwnerMessages, info.Profile, info.ViewerURL = "", nil, nil, ""
		view := model.Packet{Request: packet.Request, Info: &info, Setting: settings, TalkHistory: &info.TalkList, WhisperHistory: &info.WhisperList}
		data, err := json.Marshal(view)
		if err == nil {
			if text := answer(data); text != "" {
				return text
			}
		}
		return localAction(packet)
	}
}

// 満席・予算切れ・外部障害でも、有効な生存者から行動先を選んで対戦を続ける。
func localAction(packet model.Packet) string {
	request := *packet.Request
	if request == model.R_TALK || request == model.R_WHISPER {
		return model.T_OVER
	}
	info := packet.Info
	var targets []string
	for other, status := range info.StatusMap {
		if status != model.S_ALIVE || other == info.Agent {
			continue
		}
		if request == model.R_ATTACK && info.RoleMap[other] == model.R_WEREWOLF {
			continue
		}
		targets = append(targets, other.GameName)
	}
	if len(targets) == 0 {
		return "None"
	}
	return targets[rand.IntN(len(targets))]
}
