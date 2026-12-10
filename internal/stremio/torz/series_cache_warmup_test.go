package stremio_torz

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWarmSeriesCacheSkipsCheckedHashesAndChunks(t *testing.T) {
	t.Parallel()
	hashes := []string{"AAA", "bbb", "bbb"}
	for i := range 250 {
		hashes = append(hashes, fmt.Sprintf("h%03d", i))
	}
	var chunks [][]string
	count := warmSeriesCache(hashes, []string{"aaa"}, func(chunk []string) {
		chunks = append(chunks, chunk)
	}, 0)

	// "AAA" was already checked for the episode, "bbb" appears twice.
	assert.Equal(t, 251, count)
	assert.Len(t, chunks, 3)
	assert.Len(t, chunks[0], seriesWarmupChunkSize)
	assert.Equal(t, "bbb", chunks[0][0])
	assert.Len(t, chunks[2], 51)
}

func TestWarmSeriesCacheIsBounded(t *testing.T) {
	t.Parallel()
	hashes := make([]string, seriesWarmupMaxHashes+10)
	for i := range hashes {
		hashes[i] = fmt.Sprintf("h%05d", i)
	}
	checked := 0
	count := warmSeriesCache(hashes, nil, func(chunk []string) { checked += len(chunk) }, 0)
	assert.Equal(t, seriesWarmupMaxHashes, count)
	assert.Equal(t, seriesWarmupMaxHashes, checked)
}
