package room

import (
	"bytes"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

// 写真はルームに閉じ込める。nil は変更なし、空のスライスは削除を表す。
func (m *Manager) SetAvatar(r *Room, sess *Session, photo []byte, expression string) error {
	if sess == nil || (photo == nil && expression == "") || (expression != "" && !model.ValidExpression(expression)) {
		return ErrInvalidInput
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	seat := r.seatByUser(sess.UserID)
	if seat == nil {
		return ErrNotAllowed
	}
	// 開始後の表情はAIの公開発言でだけ変える。写真の取り下げは対戦中も認める。
	if r.Status != StatusWaiting && !(r.Status == StatusRunning && photo != nil && len(photo) == 0 && expression == "") {
		return ErrAlreadyStarted
	}
	if expression != "" {
		seat.Expression = expression
	}
	if photo != nil {
		seat.photo, seat.photoID = bytes.Clone(photo), ""
		if len(photo) > 0 {
			seat.photoID = genToken(12)
		}
	}
	m.broadcastLocked(r)
	return nil
}

// 画像の取り替え後、過去に配ったURLから新しい画像は取得できないようにする。
func (r *Room) Avatar(seatID, photoID string) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, seat := range r.Seats {
		if seat.ID == seatID && photoID != "" && seat.photoID == photoID {
			return bytes.Clone(seat.photo)
		}
	}
	return nil
}
