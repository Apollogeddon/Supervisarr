package arr

import "testing"

func TestRank(t *testing.T) {
	for name, tc := range map[string]struct {
		a, b Release
		want int
	}{
		"quality first":                 {Release{Weight: 1201, Score: -10}, Release{Weight: 1101, Score: 90}, 1},
		"then score":                    {Release{Weight: 1101, Score: 50}, Release{Weight: 1101, Score: 20}, 1},
		"a repack isn't better quality": {Release{Weight: 1102, Score: -380}, Release{Weight: 1101, Score: 230}, -1},
		"nor is a real proper":          {Release{Weight: 1112}, Release{Weight: 1101}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Rank(tc.a, tc.b); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
			if got := Rank(tc.b, tc.a); got != -tc.want {
				t.Errorf("the other way round got %d, want %d", got, -tc.want)
			}
		})
	}
}
