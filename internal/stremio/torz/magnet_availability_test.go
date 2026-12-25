package stremio_torz

import (
	"reflect"
	"slices"
	"testing"

	"github.com/MunifTanjim/go-ptt"
	stremio_transformer "github.com/MunifTanjim/stremthru/internal/stremio/transformer"
	"github.com/MunifTanjim/stremthru/stremio"
)

func TestDebridCandidateHashesUsesVisibleUniqueHashes(t *testing.T) {
	streams := []WrappedStream{
		{},
		{R: &stremio_transformer.StreamExtractorResult{Hash: "abcdef"}},
		{R: &stremio_transformer.StreamExtractorResult{Hash: "ABCDEF"}},
		{R: &stremio_transformer.StreamExtractorResult{Hash: ""}},
		{R: &stremio_transformer.StreamExtractorResult{Hash: "123456"}},
	}
	got := debridCandidateHashes(streams)
	want := []string{"abcdef", "123456"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("checked hashes = %v; want %v", got, want)
	}
}

func TestCopyPackStreamsSkipsShownAndCachedAndCopies(t *testing.T) {
	stored := []WrappedStream{
		{Stream: &stremio.Stream{}, R: &stremio_transformer.StreamExtractorResult{Hash: "AAA"}},
		{Stream: &stremio.Stream{}, R: &stremio_transformer.StreamExtractorResult{Hash: "bbb"}},
		{Stream: &stremio.Stream{}, R: &stremio_transformer.StreamExtractorResult{Hash: "ccc"}},
		{Stream: &stremio.Stream{}, R: &stremio_transformer.StreamExtractorResult{Hash: "ccc"}},
	}
	got := copyPackStreams(stored, []string{"aaa"}, map[string]string{"bbb": "TB"})
	if len(got) != 1 || got[0].R.Hash != "ccc" {
		t.Fatalf("got %v", got)
	}
	// Rendering sets store fields; the stored stream must stay untouched.
	got[0].R.Store.Code = "TB"
	got[0].Stream.Name = "changed"
	if stored[2].R.Store.Code != "" || stored[2].Stream.Name != "" {
		t.Fatal("stored stream was changed through the copy")
	}
}

func TestUncachedPackHashes(t *testing.T) {
	got := uncachedPackHashes(
		[]string{"aaa", "BBB", "ccc", "ddd", "ddd"},
		[]string{"AAA"}, // already shown for the episode
		map[string]string{"bbb": "TB", "ccc": ""}, // bbb cached, ccc not
	)
	if !slices.Equal(got, []string{"ccc", "ddd"}) {
		t.Fatalf("got %v", got)
	}
}

func TestWithKnownSeasonDropsUnknownSeason(t *testing.T) {
	streams := []WrappedStream{
		{R: &stremio_transformer.StreamExtractorResult{Hash: "pack", Result: &ptt.Result{Seasons: []int{2}}}},
		{R: &stremio_transformer.StreamExtractorResult{Hash: "unknown", Result: &ptt.Result{}}},
		{R: &stremio_transformer.StreamExtractorResult{Hash: "noresult"}},
	}
	got := withKnownSeason(streams)
	if len(got) != 1 || got[0].R.Hash != "pack" {
		t.Fatalf("got %v", got)
	}
}
