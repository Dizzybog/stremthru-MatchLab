package stremio_torz

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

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

func TestAwaitDebridAvailabilityBlocksUntilProviderReturns(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	var result debridAvailability
	var err error
	go func() {
		result, err = awaitDebridAvailability(func() debridAvailability {
			close(started)
			<-release
			return debridAvailability{ByHash: map[string]string{"abc": "RD"}}
		})
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("debrid check never started")
	}
	select {
	case <-done:
		t.Fatal("returned availability before provider completed")
	default:
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("availability did not return after provider completed")
	}
	if err != nil || result.ByHash["abc"] != "RD" {
		t.Fatalf("availability = %#v, error = %v", result, err)
	}
}

func TestAwaitDebridAvailabilityDistinguishesProviderErrorFromUncached(t *testing.T) {
	providerErr := errors.New("debrid temporarily unavailable")
	_, err := awaitDebridAvailability(func() debridAvailability {
		return debridAvailability{HasErr: true, Err: []error{providerErr}}
	})
	if !errors.Is(err, providerErr) {
		t.Fatalf("provider failure should not be treated as uncached: %v", err)
	}
	_, err = awaitDebridAvailability(func() debridAvailability {
		return debridAvailability{HasErr: true}
	})
	if err == nil {
		t.Fatal("provider failure without a detailed error must still return an error")
	}

	uncached, err := awaitDebridAvailability(func() debridAvailability {
		return debridAvailability{ByHash: map[string]string{}}
	})
	if err != nil || len(uncached.ByHash) != 0 {
		t.Fatalf("completed uncached lookup = %#v, error = %v", uncached, err)
	}

	partial, err := awaitDebridAvailability(func() debridAvailability {
		return debridAvailability{
			ByHash:       map[string]string{"abc": "RD"},
			FailedStores: map[string]struct{}{"TB": {}},
			HasErr:       true,
			Err:          []error{providerErr},
		}
	})
	if err != nil || partial.ByHash["abc"] != "RD" {
		t.Fatalf("partial successful lookup = %#v, error = %v", partial, err)
	}
	if _, found := partial.FailedStores["TB"]; !found {
		t.Fatal("failed provider must remain excluded from uncached streams")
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
