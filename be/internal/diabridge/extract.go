package diabridge

import (
	"slices"
	"strings"
)

// modelMarker is the segment of the Vertex-shaped path that precedes the model
// id. Dia's handler splits the path on the same text.
const modelMarker = "publishers/anthropic/models/"

// modelFromPath pulls the model id out of a Vertex-shaped request path such as
// /v1/projects/p/locations/l/publishers/anthropic/models/claude-opus-4-8:streamRawPredict
// and returns the bare id. It reports ok false when the path is not that shape,
// which is what a caller logging an unknown Dia request wants to know.
func modelFromPath(p string) (string, bool) {
	_, after, found := strings.Cut(p, modelMarker)
	if !found {
		return "", false
	}
	id := strings.TrimPrefix(after, "/")
	// The endpoint suffix is separated by a colon, and the handler's own
	// pattern for the model stops at the first colon too.
	if i := strings.IndexByte(id, ':'); i >= 0 {
		id = id[:i]
	}
	if id == "" {
		return "", false
	}
	return id, true
}

// diaModels are the models Dia's gateway serves on every hop of a turn, each
// measured by switching to it after another model had already run.
//
// claude-sonnet-5-5 is deliberately absent. Dia's handler builds exactly one
// gateway per turn and it is a Vertex one, and Vertex answers 400 "not
// whitelisted for use-case [dia-browser]" for that one name. Offering it would
// mean a model that answers most turns and then fails the moment a session
// changes model.
var diaModels = []string{
	"claude-opus-5-5",
	"claude-opus-5",
	"claude-opus-4-8",
	"claude-sonnet-5",
	"claude-opus-4-6",
}

// isSupportedDiaModel reports whether model is whitelisted by Dia's Vertex backend.
func isSupportedDiaModel(m string) bool {
	return slices.Contains(diaModels, m)
}
