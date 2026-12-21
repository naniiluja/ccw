package diabridge

// Prompt-cache breakpoints for the back face.
//
// Dia's gateway caches whatever sits before a cache_control marker, and it puts
// a marker of its own at the end of the system prompt. A conversation that
// carries no marker in its messages therefore caches only the tools and the
// system prompt: measured on a real session, 13.5K tokens read from the cache
// against 16K to 23K fresh tokens on every turn, a hit rate under half. One
// marker on the last block of the conversation moves the cache edge to the end
// of the prompt: the same request written twice reads back all of it and leaves
// four fresh tokens.
//
// Claude Code does send such markers, but ccw removes the ones on the system
// blocks so the gateway's own marker does not push the request past the
// breakpoint limit, and a client that sends none leaves the conversation
// uncached. So when no message carries a marker, the bridge adds its own.

const (
	// maxCachePoints is the most markers a request carries once the bridge has
	// added its own, counted over tools, system and messages. The gateway
	// accepted four from a client in a measurement, and adds one of its own, so
	// three leaves headroom: a refused request ends the handler turn.
	maxCachePoints = 3
	// tailCachePoints is how many markers the bridge adds: the last user turn,
	// and the user turn before it. The second one keeps the previous request's
	// cache entry within reach when a turn adds many blocks, because a lookup
	// only walks a limited number of blocks back from a marker.
	tailCachePoints = 2
)

// addCacheBreakpoints marks the tail of an unmarked conversation. A request
// whose messages already carry a marker is the client's own choice and is left
// alone, so the call is idempotent. Markers are added to the last block of the
// last user turns, in order, until the request holds maxCachePoints in all.
func addCacheBreakpoints(body map[string]any) {
	messages, _ := body["messages"].([]any)
	if len(messages) == 0 || countMarkers(messages, messageBlocks) > 0 {
		return
	}
	held := countMarkers(body["tools"], directBlocks) + countMarkers(body["system"], systemBlocks)
	budget := min(tailCachePoints, maxCachePoints-held)
	for i := len(messages) - 1; i >= 0 && budget > 0; i-- {
		msg, _ := messages[i].(map[string]any)
		if msg["role"] != "user" {
			continue
		}
		if markLastBlock(msg) {
			budget--
		}
	}
}

// markLastBlock puts a cache_control marker on the last block of a message that
// can carry one, turning a plain string turn into a text block to hold it. It
// reports whether it placed a marker. Thinking blocks cannot carry one, and an
// empty text block is skipped because the API refuses to cache it.
func markLastBlock(msg map[string]any) bool {
	if text, ok := msg["content"].(string); ok {
		if text == "" {
			return false
		}
		msg["content"] = []any{map[string]any{
			"type": "text", "text": text,
			"cache_control": map[string]any{"type": "ephemeral"},
		}}
		return true
	}
	blocks, _ := msg["content"].([]any)
	for i := len(blocks) - 1; i >= 0; i-- {
		block, _ := blocks[i].(map[string]any)
		if !canCarryMarker(block) {
			continue
		}
		block["cache_control"] = map[string]any{"type": "ephemeral"}
		return true
	}
	return false
}

// canCarryMarker reports whether a content block may hold cache_control.
func canCarryMarker(block map[string]any) bool {
	switch block["type"] {
	case "thinking", "redacted_thinking":
		return false
	case "text":
		text, _ := block["text"].(string)
		return text != ""
	}
	return block != nil
}

// How countMarkers reaches the blocks of each part of a request: messages hold
// their blocks one level down, the system prompt is a block list or a string,
// and tool definitions carry the marker themselves.
const (
	messageBlocks = iota
	systemBlocks
	directBlocks
)

// countMarkers counts the cache_control markers in one part of a request.
func countMarkers(part any, shape int) int {
	n := 0
	items, _ := part.([]any)
	for _, item := range items {
		m, _ := item.(map[string]any)
		switch shape {
		case messageBlocks:
			for _, block := range blocksOf(m["content"]) {
				if bm, _ := block.(map[string]any); bm["cache_control"] != nil {
					n++
				}
			}
		default:
			if m["cache_control"] != nil {
				n++
			}
		}
	}
	return n
}

// blockDigest digests a block without its cache_control marker. The bridge moves
// markers from turn to turn, and a marker is not part of the cached content, so
// leaving it in would report a prefix change where there is none.
func blockDigest(block any) string {
	m, ok := block.(map[string]any)
	if !ok || m["cache_control"] == nil {
		return digest(block)
	}
	plain := make(map[string]any, len(m))
	for k, v := range m {
		if k != "cache_control" {
			plain[k] = v
		}
	}
	return digest(plain)
}
