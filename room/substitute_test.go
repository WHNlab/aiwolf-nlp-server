package room

import (
	"encoding/json"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/stretchr/testify/require"
)

func TestSubstituteOnlyReceivesSeatView(t *testing.T) {
	self := &model.Agent{GameName: "自分", KeyPhrase: "鍵", Role: model.R_WEREWOLF}
	friend := &model.Agent{GameName: "仲間", Role: model.R_WEREWOLF}
	target := &model.Agent{GameName: "候補", Role: model.R_SEER}
	dead := &model.Agent{GameName: "死亡", Role: model.R_POSSESSED}
	description := "個別情報"
	info := &model.Info{Agent: self, OwnerMessages: []string{"秘密の助言"}, KeyPhrase: self.KeyPhrase, Profile: &description,
		StatusMap: map[*model.Agent]model.Status{self: model.S_ALIVE, friend: model.S_ALIVE, target: model.S_ALIVE, dead: model.S_DEAD},
		RoleMap:   map[*model.Agent]model.Role{self: model.R_WEREWOLF, friend: model.R_WEREWOLF},
		TalkList:  []model.Talk{{Text: "公開の発言", Agent: *target}},
	}
	packet := model.Packet{Request: &model.R_ATTACK, Info: info}
	settings := &model.Setting{AgentCount: 5}
	called := false
	answer := rentalResponder(settings, func(data []byte) string {
		called = true
		require.True(t, json.Valid(data))
		for _, secret := range []string{"SEER", "POSSESSED", "個別情報", "鍵", "秘密の助言", "owner_messages", "key_phrase"} {
			require.NotContains(t, string(data), secret)
		}
		require.Contains(t, string(data), "公開の発言")
		return "候補"
	})
	require.Equal(t, "候補", answer(packet))
	require.True(t, called)
	require.Equal(t, "秘密の助言", info.OwnerMessages[0])
	require.Equal(t, "鍵", info.KeyPhrase)
	for _, failed := range []func([]byte) string{func([]byte) string { return "" }, func([]byte) string { panic("失敗") }} {
		require.Equal(t, "候補", rentalResponder(settings, failed)(packet))
	}
	for range 20 {
		require.Equal(t, "候補", localAction(packet))
	}
	packet.Request = &model.R_TALK
	require.Equal(t, model.T_OVER, localAction(packet))
}

func TestSubstitutionPrivateUntilFinished(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	host, _ := m.GetOrCreateSession("")
	r, err := m.CreateRoom(host, CreateParams{UserName: "本人", AgentCount: 5})
	require.NoError(t, err)
	r.mu.Lock()
	r.Status = StatusRunning
	seat := r.seatByUser(host.UserID)
	seat.AgentIdx = 1
	seat.Role = "SEER"
	r.mu.Unlock()
	require.NoError(t, m.Leave(r, host))
	require.NoError(t, m.Leave(r, host))
	require.ErrorIs(t, m.SendAdvice(r, host, "助言"), ErrNotAllowed)
	token, _, _ := r.AgentSeat(host)
	require.Empty(t, token)
	require.Nil(t, r.InviteFor(host, "ws://localhost", "http://localhost"))
	mine := r.Project(host)
	require.Equal(t, false, mine["viewer"].(map[string]any)["can_consult"])
	seatState := func(sess *Session) map[string]any {
		for _, value := range r.Project(sess)["seats"].([]map[string]any) {
			if value["agent_idx"] == 1 {
				return value
			}
		}
		return nil
	}
	require.Equal(t, "local", seatState(host)["substitute"])
	require.NotContains(t, seatState(nil), "substitute")
	r.mu.Lock()
	r.Status = StatusFinished
	r.mu.Unlock()
	require.Equal(t, "local", seatState(nil)["substitute"])
}

type rentedStandIn struct {
	batchRentalDriver
	acquired, detached, ended int
}

func (d *rentedStandIn) AcquireSubstitute(*Room, *Seat) func([]byte) string {
	d.acquired++
	return func([]byte) string { return "応答" }
}

func (d *rentedStandIn) Detach(*Seat)    { d.detached++ }
func (d *rentedStandIn) EndMatch(string) { d.ended++ }

func TestRoomAcquiresOneRentalAndReleasesAfterGame(t *testing.T) {
	other, _ := newBatchRentalManager(t)
	manager := NewManager(other.base, nil)
	d := &rentedStandIn{}
	manager.SetRentalDriver(d)
	r, host := createRoom(t, manager, "external")
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Status = StatusRunning
	seat := r.seatByUser(host.UserID)
	answer := manager.takeOverLocked(r, seat)
	require.Equal(t, "rental", seat.Substitute)
	require.Equal(t, "応答", answer(model.Packet{Request: &model.R_TALK, Info: &model.Info{}}))
	manager.takeOverLocked(r, seat)
	require.Equal(t, 1, d.acquired)
	manager.releaseGameLocked(r)
	require.Nil(t, seat.responder)
	require.Equal(t, 1, d.detached)
	require.Equal(t, 1, d.ended)
}
