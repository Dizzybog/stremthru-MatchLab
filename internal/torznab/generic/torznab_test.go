package generic

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	torznab_client "github.com/MunifTanjim/stremthru/internal/torznab/client"
	"github.com/MunifTanjim/stremthru/internal/znab"
	"github.com/stretchr/testify/require"
)

// Some indexers leave <server> and <searching> out of their capabilities.
func TestSearchWithMinimalCaps(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Query().Get("t") == "caps" {
			io.WriteString(w, `<caps><categories/></caps>`)
			return
		}
		io.WriteString(w, `<rss version="2.0"><channel><item><title>Dune 2021</title><enclosure length="1000"/></item></channel></rss>`)
	}))
	t.Cleanup(server.Close)
	client := NewClient(&TorznabClientConfig{BaseURL: server.URL, APIKey: "key", Name: "My Indexer"})

	query, err := client.NewSearchQuery(func(caps torznab_client.Caps) torznab_client.Function {
		require.False(t, caps.SupportsFunction(znab.FunctionSearchTV))
		return znab.FunctionSearch
	})
	require.NoError(t, err)
	items, err := client.Search(context.Background(), query.Set(znab.SearchParamQ, "dune").Values())
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "My Indexer", items[0].Indexer)
}
