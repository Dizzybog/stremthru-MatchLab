package torrent_info

import (
	"strings"
	"testing"

	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/MunifTanjim/stremthru/internal/matchlab"
	"github.com/stretchr/testify/require"
)

func TestUnparsedQueries(t *testing.T) {
	setupTestDB(t)
	current := matchlab.ParserVersion
	for _, row := range []struct {
		id, input string
		version   int
		retry     string
	}{
		{"a", "Title", current, "NULL"},               // up to date
		{"b", "Old title", current, "NULL"},           // title changed
		{"c", "Title", 9000, "NULL"},                  // native parser version
		{"d", "", 0, "NULL"},                          // never parsed: listed once
		{"e", "", 0, db.CurrentTimestamp + " + 3600"}, // waits for a retry
	} {
		_, err := db.Exec("INSERT INTO torrent_info (hash, t_title, src, parser_input, parser_version, matchlab_parse_retry_at) VALUES (?, 'Title', 'dht', ?, ?, "+row.retry+")",
			strings.Repeat(row.id, 40), row.input, row.version)
		require.NoError(t, err)
	}
	list := func(query string, limit int) (ids []string) {
		hashes, err := listHashes("SELECT hash FROM ("+query+") q", limit, limit, limit)
		require.NoError(t, err)
		for _, hash := range hashes {
			ids = append(ids, hash[:1])
		}
		return ids
	}
	require.ElementsMatch(t, []string{"b", "c", "d"}, list(get_matchlab_unparsed_query, 10))
	require.ElementsMatch(t, []string{"a", "b", "d", "e"}, list(get_local_reparse_query, 10))
	require.Len(t, list(get_matchlab_unparsed_query, 2), 2)
}
