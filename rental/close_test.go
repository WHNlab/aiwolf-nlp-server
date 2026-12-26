package rental

import (
	"errors"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
)

func TestAttachRejectedAfterClose(t *testing.T) {
	m := NewManager(model.Config{}, "dummy", t.TempDir())
	m.Close()
	err := m.Attach(&room.Room{}, &room.Seat{}, "a", "", nil)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("停止後にワーカーを起動できました: %v", err)
	}
}
