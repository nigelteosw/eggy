package google

import "testing"

// A requested count outside (0, ceiling] takes the product's default rather
// than the ceiling: that is how every list call has always read it.
func TestResultCountKeepsInRangeRequestsAndDefaultsTheRest(t *testing.T) {
	cases := []struct{ requested, want int }{
		{5, 5}, {50, 50}, {0, 10}, {-3, 10}, {51, 10},
	}
	for _, c := range cases {
		if got := resultCount(c.requested, 10, 50); got != c.want {
			t.Errorf("resultCount(%d, 10, 50) = %d, want %d", c.requested, got, c.want)
		}
	}
}
