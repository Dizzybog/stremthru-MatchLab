package stremio_torz

import (
	"errors"
	"slices"
	"strings"
)

// debridAvailability contains only completed provider responses. An empty
// ByHash with HasErr=false means the provider checked the hashes and none
// are cached; an empty result after a provider error is not a cache miss.
type debridAvailability struct {
	ByHash       map[string]string
	FailedStores map[string]struct{}
	Err          []error
	HasErr       bool
}

// awaitDebridAvailability is deliberately synchronous. Unlike the former
// background queue, it must finish before the stream handler labels any
// torrent as cached or uncached.
func awaitDebridAvailability(check func() debridAvailability) (debridAvailability, error) {
	result := check()
	if result.HasErr && len(result.ByHash) == 0 {
		err := errors.Join(result.Err...)
		if err == nil {
			err = errors.New("debrid availability check failed")
		}
		return result, err
	}
	return result, nil
}

// Only check hashes belonging to streams that will actually be rendered.
// Deduplicating also prevents repeated checks for multiple files per torrent.
func debridCandidateHashes(streams []WrappedStream) []string {
	hashes := make([]string, 0, len(streams))
	seen := make(map[string]struct{}, len(streams))
	for i := range streams {
		result := streams[i].R
		if result == nil || result.Hash == "" {
			continue
		}
		key := strings.ToLower(result.Hash)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		hashes = append(hashes, result.Hash)
	}
	return hashes
}

// appendMissingHashes returns hashes followed by the extra hashes it does not
// already hold, compared case-insensitively.
func appendMissingHashes(hashes, extra []string) []string {
	if len(extra) == 0 {
		return hashes
	}
	seen := make(map[string]struct{}, len(hashes)+len(extra))
	for _, hash := range hashes {
		seen[strings.ToLower(hash)] = struct{}{}
	}
	result := slices.Clone(hashes)
	for _, hash := range extra {
		key := strings.ToLower(hash)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, hash)
	}
	return result
}

// uncachedPackHashes returns the pack hashes that are not shown already and
// that no debrid service reported as cached, compared case-insensitively.
func uncachedPackHashes(packHashes, shown []string, isCachedByHash map[string]string) []string {
	skip := make(map[string]struct{}, len(shown)+len(isCachedByHash))
	for _, hash := range shown {
		skip[strings.ToLower(hash)] = struct{}{}
	}
	for hash, storeCode := range isCachedByHash {
		if storeCode != "" {
			skip[strings.ToLower(hash)] = struct{}{}
		}
	}
	result := []string{}
	for _, hash := range packHashes {
		key := strings.ToLower(hash)
		if _, ok := skip[key]; ok {
			continue
		}
		skip[key] = struct{}{}
		result = append(result, hash)
	}
	return result
}
