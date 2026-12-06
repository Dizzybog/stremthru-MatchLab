package torznab_indexer

import "testing"

func TestIsFeedOnly(t *testing.T) {
	cases := []struct {
		disabled, scrapeFeed, want bool
	}{
		{false, false, false},
		{false, true, false},
		{true, false, false},
		{true, true, true},
	}
	for _, c := range cases {
		i := TorznabIndexer{Disabled: c.disabled, ScrapeFeed: c.scrapeFeed}
		if got := i.IsFeedOnly(); got != c.want {
			t.Errorf("disabled=%v scrape_feed=%v: got %v, want %v", c.disabled, c.scrapeFeed, got, c.want)
		}
	}
}
