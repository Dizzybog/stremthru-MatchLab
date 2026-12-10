package stremio_torz

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func noneKnown([]string) map[string]bool { return nil }

func TestWarmSeriesCacheSkipsCheckedAndKnownHashes(t *testing.T) {
	t.Parallel()
	hashes := []string{"AAA", "bbb", "bbb", "CCC"}
	for i := range 250 {
		hashes = append(hashes, fmt.Sprintf("h%03d", i))
	}
	var chunks [][]string
	count, completed := warmSeriesCache(hashes, []string{"aaa"}, func(todo []string) map[string]bool {
		// "ccc" is already cached with its files listed.
		assert.Contains(t, todo, "ccc")
		return map[string]bool{"ccc": true}
	}, func(chunk []string) bool {
		chunks = append(chunks, chunk)
		return true
	}, 0)

	// "AAA" was already checked for the episode, "bbb" appears twice.
	assert.True(t, completed)
	assert.Equal(t, 251, count)
	assert.Len(t, chunks, 3)
	assert.Len(t, chunks[0], seriesWarmupChunkSize)
	assert.Equal(t, "bbb", chunks[0][0])
	assert.Len(t, chunks[2], 51)
	for _, chunk := range chunks {
		assert.NotContains(t, chunk, "ccc")
	}
}

func TestWarmSeriesCacheStopsWhenRateLimited(t *testing.T) {
	t.Parallel()
	hashes := make([]string, 250)
	for i := range hashes {
		hashes[i] = fmt.Sprintf("h%03d", i)
	}
	calls := 0
	count, completed := warmSeriesCache(hashes, nil, noneKnown, func([]string) bool {
		calls++
		return false
	}, 0)
	assert.False(t, completed)
	assert.Equal(t, 1, calls)
	assert.Equal(t, seriesWarmupChunkSize, count)
}

func TestWarmSeriesCacheIsBounded(t *testing.T) {
	t.Parallel()
	hashes := make([]string, seriesWarmupMaxHashes+10)
	for i := range hashes {
		hashes[i] = fmt.Sprintf("h%05d", i)
	}
	checked := 0
	count, completed := warmSeriesCache(hashes, nil, noneKnown, func(chunk []string) bool {
		checked += len(chunk)
		return true
	}, 0)
	assert.True(t, completed)
	assert.Equal(t, seriesWarmupMaxHashes, count)
	assert.Equal(t, seriesWarmupMaxHashes, checked)
}
