package stremio_torz

import "strings"

// debridCandidateHashes returns the hashes to check: only those belonging
// to streams that will actually be rendered, each once.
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
