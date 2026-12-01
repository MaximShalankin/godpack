package demo

import "testing"

func TestSum(t *testing.T) {
	cases := []struct {
		a, b, want int
	}{{2, 3, 5}, {-1, 4, 3}, {0, 0, 0}}
	for _, c := range cases {
		if got := Sum(c.a, c.b); got != c.want {
			t.Errorf("Sum(%d,%d)=%d, want %d", c.a, c.b, got, c.want)
		}
	}
}
