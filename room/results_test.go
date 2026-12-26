package room

import (
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/store"
	"github.com/stretchr/testify/require"
)

func TestCountOnlyOwnerSeatsOnCompletedMatches(t *testing.T) {
	p, err := store.NewPlayers(t.TempDir())
	require.NoError(t, err)
	manager := Manager{Players: p}
	r := &Room{Seats: []*Seat{
		{UserID: "本人", Role: "POSSESSED", player: store.Device(store.NewDevice())},
		{UserID: "参加者", Role: "VILLAGER", player: store.Device(store.NewDevice()), Source: "rental"},
		{UserID: "交代", Role: "WEREWOLF", player: store.Device(store.NewDevice()), Substitute: "local"},
		{ManagedBy: "本人", Role: "VILLAGER", player: store.Device(store.NewDevice())},
	}}
	manager.recordResultsLocked(r, model.T_NONE)
	manager.recordResultsLocked(r, model.T_WEREWOLF)
	for i, want := range [][3]int{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}, {0, 0, 0}} {
		out, err := p.Profile(r.Seats[i].player)
		require.NoError(t, err)
		require.Equal(t, want, [3]int{out.Wins, out.Losses, out.Substituted})
	}
}
