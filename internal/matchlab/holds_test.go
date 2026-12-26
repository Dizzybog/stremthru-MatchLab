package matchlab

import "testing"

func TestResponseHolds(t *testing.T) {
	r := func(sidStart, sidEnd, asidStart, asidEnd string) Response {
		ptr := func(s string) *string {
			if s == "" {
				return nil
			}
			return &s
		}
		return Response{ptr(sidStart), ptr(sidEnd), ptr(asidStart), ptr(asidEnd)}
	}
	episode := Wanted{IMDbId: "tt2560140", Season: 4, Episode: 5}
	part := Wanted{AniDBId: "14977", AniDBEpisode: 5}
	movie := Wanted{IMDbId: "tt0245429"}

	for name, tc := range map[string]struct {
		r            Response
		w            Wanted
		holds, known bool
	}{
		"episode":              {r("tt2560140:4:5", "tt2560140:4:5", "", ""), episode, true, true},
		"other episode":        {r("tt2560140:4:6", "tt2560140:4:6", "", ""), episode, false, true},
		"other title":          {r("tt0903747:4:5", "tt0903747:4:5", "", ""), episode, false, true},
		"season pack":          {r("tt2560140:4:1", "tt2560140:4:30", "", ""), episode, true, true},
		"series pack":          {r("tt2560140:1:1", "tt2560140:5:1", "", ""), episode, true, true},
		"other season":         {r("tt2560140:1:1", "tt2560140:3:22", "", ""), episode, false, true},
		"title without season": {r("tt2560140", "tt2560140", "", ""), episode, false, false},
		"no match":             {r("", "", "", ""), episode, false, false},
		"anidb episode":        {r("", "", "14977:5", "14977:5"), part, true, true},
		"other anidb episode":  {r("", "", "14977:6", "14977:16"), part, false, true},
		"several anidb works":  {r("", "", "14444:1", "17303:2"), part, false, false},
		"movie":                {r("tt0245429", "tt0245429", "", ""), movie, true, true},
		"other movie":          {r("tt1160419", "tt1160419", "", ""), movie, false, true},
	} {
		if holds, known := tc.r.Holds(tc.w); holds != tc.holds || known != tc.known {
			t.Errorf("%s: got %v %v, want %v %v", name, holds, known, tc.holds, tc.known)
		}
	}
}
