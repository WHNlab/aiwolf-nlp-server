package rental

import (
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/room"
)

func TestRentalCapacity(t *testing.T) {
	t.Setenv("AIWOLF_RENTAL_DAILY_USD", "1")
	m := &Manager{budget: NewBudgetInMemory(), workers: map[*room.Seat]*worker{}}
	if ok, _, slots, full := m.Capacity(); ok || slots != 0 || full {
		t.Fatal("無効時の満席表示")
	}
	m.client = &openAIClient{}
	for i := 0; i <= 3; i++ {
		if ok, _, slots, full := m.Capacity(); ok != (i < 3) || slots != 3-i || full != (i == 3) {
			t.Fatal(i, slots, ok, full)
		}
		if i < 3 {
			m.workers[&room.Seat{}] = &worker{}
		}
	}
	if err := m.Attach(&room.Room{}, &room.Seat{}, "", "", nil); err != ErrNoWorkers {
		t.Fatal(err)
	}
}
