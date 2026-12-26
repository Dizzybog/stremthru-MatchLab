package torznab

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/MunifTanjim/stremthru/internal/imdb_title"
	"github.com/MunifTanjim/stremthru/internal/matchlab"
	"github.com/stretchr/testify/require"
)

func TestSearchTitleIdsPrefersMatchLab(t *testing.T) {
	origDefault, origSearch := matchlab.Default, imdb_title.SearchIds
	t.Cleanup(func() { matchlab.Default, imdb_title.SearchIds = origDefault, origSearch })

	var nativeType imdb_title.SearchTitleType
	imdb_title.SearchIds = func(_ string, titleType imdb_title.SearchTitleType, _ int, _ bool, _ int) ([]string, error) {
		nativeType = titleType
		return []string{"tt0000009"}, nil
	}
	var status int
	var answer, path string
	var input map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, input = r.URL.Path, nil
		json.NewDecoder(r.Body).Decode(&input)
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
	t.Cleanup(server.Close)
	client, err := matchlab.NewClient(server.URL, time.Second, 1)
	require.NoError(t, err)

	const found = `{"results":[{"imdb_id":"tt6468322","title":"La casa de papel"},{"imdb_id":"tt13696452"}]}`
	native := []string{"tt0000009"}
	for name, tc := range map[string]struct {
		client *matchlab.Client
		status int
		answer string
		want   []string
	}{
		"ranked ids":         {client, 200, found, []string{"tt6468322", "tt13696452"}},
		"no hit":             {client, 200, `{"results":[]}`, native},
		"server without API": {client, 404, ``, native},
		"indexing":           {client, 503, `{"error":"indexing"}`, native},
		"invalid id":         {client, 200, `{"results":[{"imdb_id":"x"}]}`, native},
		"off":                {nil, 200, found, native},
	} {
		t.Run(name, func(t *testing.T) {
			matchlab.Default, status, answer = tc.client, tc.status, tc.answer
			ids, err := searchTitleIds(Query{Q: "Money Heist", Categories: []int{5000}, Year: 2017}, 5)
			require.NoError(t, err)
			require.Equal(t, tc.want, ids)
		})
	}

	require.Equal(t, imdb_title.SearchTitleTypeShow, nativeType)
	require.Equal(t, "/search", path)
	require.Equal(t, map[string]any{"query": "Money Heist", "type": "series", "year": 2017.0, "limit": 5.0}, input)
}
