package logic

import "testing"

func TestErrorThreshold(t *testing.T) {
	for _, c := range []struct {
		agents int
		ratio  float64
		want   int
	}{{5, 0, 1}, {4, 0.2, 1}, {5, 0.2, 1}, {9, 0.2, 2}, {13, 0.2, 3}, {15, 0.2, 3}, {5, 1, 5}} {
		if got := errorThreshold(c.agents, c.ratio); got != c.want {
			t.Errorf("errorThreshold(%d, %v) = %d, want %d", c.agents, c.ratio, got, c.want)
		}
	}
}
