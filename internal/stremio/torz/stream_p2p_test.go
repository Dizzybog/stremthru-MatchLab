package stremio_torz

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/MunifTanjim/stremthru/internal/logger"
	"github.com/MunifTanjim/stremthru/internal/server"
	stremio_shared "github.com/MunifTanjim/stremthru/internal/stremio/shared"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	"github.com/MunifTanjim/stremthru/internal/torrent_stream"
	"github.com/MunifTanjim/stremthru/internal/util"
	"github.com/MunifTanjim/stremthru/stremio"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestP2PStreams(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	goose.SetLogger(goose.NopLogger())
	require.NoError(t, goose.SetDialect("sqlite"))
	require.NoError(t, goose.Up(sqlDB, "../../../migrations/sqlite"))
	db.SetForTesting(sqlDB, t.Cleanup)

	origP2PEnabled := stremio_shared.P2PEnabled
	t.Cleanup(func() { stremio_shared.P2PEnabled = origP2PEnabled })

	const sid = "tt1234567:1:2"
	private, public, unknownIdx := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	for _, hash := range []string{private, public, unknownIdx} {
		path := "/Example.Show.S01E02." + hash[:1] + ".mkv"
		require.NoError(t, torrent_info.Upsert([]torrent_info.TorrentInfoInsertData{{
			Hash:         hash,
			TorrentTitle: "Example Show S01E02 " + hash[:1],
			Size:         1024,
			Seeders:      42,
			Leechers:     7,
			Private:      hash == private,
			Source:       torrent_info.TorrentInfoSourceIndexer,
			Files:        torrent_stream.Files{{Idx: 0, Path: path, Size: 1024}},
		}}, torrent_info.TorrentInfoCategorySeries, false))
		torrent_stream.TagStremId(hash, path, sid)
	}
	_, err = db.Exec("UPDATE torrent_stream SET i = CASE h WHEN ? THEN -1 ELSE 3 END", unknownIdx)
	require.NoError(t, err)
	_, err = db.Exec("UPDATE torrent_info SET parser_version = 9999, parser_input = t_title")
	require.NoError(t, err)

	request := func(handler http.HandlerFunc, filter string) *httptest.ResponseRecorder {
		userData, err := json.Marshal(map[string]any{
			"indexers": []any{},
			"stores":   []any{map[string]string{"c": "p2p", "t": ""}},
			"filter":   filter,
		})
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r = server.SetReqCtx(r, &server.ReqCtx{Log: logger.Scoped("test")})
		r.SetPathValue("userData", util.Base64Encode(string(userData)))
		r.SetPathValue("contentType", "series")
		r.SetPathValue("id", sid)
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	getStreams := func(handler http.HandlerFunc, filter string) map[string]stremio.Stream {
		w := request(handler, filter)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var res stremio.StreamHandlerResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
		result := map[string]stremio.Stream{}
		for _, stream := range res.Streams {
			result[stream.InfoHash] = stream
		}
		return result
	}

	for name, handler := range map[string]http.HandlerFunc{"fast": handleStream, "legacy": handleStreamLegacy} {
		t.Run(name, func(t *testing.T) {
			stremio_shared.P2PEnabled = false
			w := request(handler, "")
			require.Equal(t, http.StatusBadRequest, w.Code)
			require.Contains(t, w.Body.String(), "P2P is not enabled")

			stremio_shared.P2PEnabled = true
			streams := getStreams(handler, "")
			require.Len(t, streams, 3)
			require.NotContains(t, streams[private].Description, "👤")
			require.Contains(t, streams[public].Description, "👤 42")
			require.Equal(t, 3, streams[public].FileIndex)
			// -1 must not reach Stremio: it is not a file.
			require.Zero(t, streams[unknownIdx].FileIndex)

			// A filter must not reveal the hidden count either.
			streams = getStreams(handler, "Seeders > 10")
			require.Len(t, streams, 2)
			require.NotContains(t, streams, private)
		})
	}
}
