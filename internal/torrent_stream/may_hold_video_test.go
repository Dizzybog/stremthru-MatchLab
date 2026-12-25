package torrent_stream

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMayHoldVideo(t *testing.T) {
	video, text := File{Path: "/a.mkv", Name: "a.mkv"}, File{Path: "/a.nfo", Name: "a.nfo"}
	require.True(t, Files(nil).MayHoldVideo(), "unknown files may hold a video")
	require.True(t, Files{text, video}.MayHoldVideo())
	require.False(t, Files{text}.MayHoldVideo())
}
