package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/naniiluja/ccw/internal/translate"
	"github.com/naniiluja/ccw/internal/websearch"
)

// Routing by request class sends a kind of request to a model the admin picks,
// the way claude-code-router does: Claude Code's background and compaction
// calls to a small model, a thinking request to a reasoning model, a long one
// to a model with a large window, and so on. The config lives in the settings
// table under routingKey as JSON:
//
//	{"background":"groq/llama-3.1-8b-instant","think":"…","longContext":"…",
//	 "webSearch":"…","image":"…","longContextThreshold":60000}
//
// A class left empty keeps the caller's model.

// routingKey is the settings key that holds the routing config.
const routingKey = "routing"

// requestClassHeader is the hint Claude Code sends when the user sets
// CLAUDE_CODE_GATEWAY_HINT_HEADERS=1: main, subagent, auxiliary or compaction.
const requestClassHeader = "X-Claude-Code-Request-Class"

// defaultLongContextThreshold is the estimate above which a request is long
// when the config names no threshold; claude-code-router uses the same.
const defaultLongContextThreshold = 60000

// The request classes, named as the config keys.
const (
	classBackground  = "background"
	classThink       = "think"
	classLongContext = "longContext"
	classWebSearch   = "webSearch"
	classImage       = "image"
)

// routingConfig maps each request class to a "<provider>/<model>".
type routingConfig struct {
	Background           string `json:"background"`
	Think                string `json:"think"`
	LongContext          string `json:"longContext"`
	WebSearch            string `json:"webSearch"`
	Image                string `json:"image"`
	LongContextThreshold int64  `json:"longContextThreshold"`
}

// target is the model a class goes to, "" when the class has no mapping.
func (c routingConfig) target(class string) string {
	switch class {
	case classBackground:
		return c.Background
	case classThink:
		return c.Think
	case classLongContext:
		return c.LongContext
	case classWebSearch:
		return c.WebSearch
	case classImage:
		return c.Image
	}
	return ""
}

// routing reads the stored config; a missing or broken one maps nothing.
func (a *api) routing(ctx context.Context) routingConfig {
	var c routingConfig
	if v, _ := a.store.GetSetting(routingKey); v != "" {
		if err := json.Unmarshal([]byte(v), &c); err != nil {
			a.logFor(ctx).Warn("proxy.route.config.bad", "err", err)
			c = routingConfig{}
		}
	}
	if c.LongContextThreshold <= 0 {
		c.LongContextThreshold = defaultLongContextThreshold
	}
	return c
}

// classify names a request's class, "" for an ordinary one. The order is
// fixed: Claude Code's own header first (auxiliary and compaction are
// background; main, subagent and unknown values fall through to the body),
// then thinking on, then an estimate above threshold, then a web search tool,
// then an image block.
func classify(h http.Header, body []byte, threshold int64) string {
	switch strings.ToLower(strings.TrimSpace(h.Get(requestClassHeader))) {
	case "auxiliary", "compaction":
		return classBackground
	}
	var b struct {
		Thinking *struct {
			Type string `json:"type"`
		} `json:"thinking"`
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &b) != nil {
		return ""
	}
	switch {
	case translate.EstimateTokens(body) > threshold:
		return classLongContext
	case websearch.Hosted(body):
		return classWebSearch
	}
	for _, m := range b.Messages {
		if hasImage(m.Content) {
			return classImage
		}
	}
	if b.Thinking != nil && asksToThink(b.Thinking.Type, effortOf(body)) {
		return classThink
	}
	return ""
}

// asksToThink reports whether a request wants more thinking than usual. A fixed
// budget is a choice the caller made. Adaptive thinking is not: Claude Code sends
// it with every turn, so there the effort decides, and a request that names no
// effort runs at the API's own default, which is high.
func asksToThink(kind, effort string) bool {
	switch kind {
	case "enabled":
		return true
	case "adaptive":
		return effort != "low" && effort != "medium"
	}
	return false
}

// hasImage reports whether a message's content holds an image block, in the
// Anthropic (image) or OpenAI (image_url, input_image) shape.
func hasImage(content json.RawMessage) bool {
	if !bytes.HasPrefix(bytes.TrimSpace(content), []byte("[")) {
		return false
	}
	var blocks []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return false
	}
	for _, bl := range blocks {
		switch bl.Type {
		case "image", "image_url", "input_image":
			return true
		}
	}
	return false
}

// routeByClass replaces the request's model with the one its class maps to,
// before selectTargets picks the accounts.
//
// A model that names a known provider ("groq/llama-3.3-70b-versatile") is the
// caller's explicit choice and is never replaced, whatever its class: routing
// only fills in for a bare model id, which is what Claude Code sends for a
// tier the user did not pin. req.original keeps the client's body as sent.
func (a *api) routeByClass(r *http.Request, req *v1Request) {
	if prov, _ := a.splitModel(req.model); prov != "" {
		return
	}
	cfg := a.routing(r.Context())
	class := classify(r.Header, req.body, cfg.LongContextThreshold)
	to := cfg.target(class)
	if to == "" {
		return
	}
	body, ok := setModel(req.body, to)
	if !ok {
		return
	}
	// Only the class and the model names are logged, never the body.
	a.logFor(r.Context()).Info("proxy.route.class", "class", class, "from", req.model, "model", to)
	req.body, req.model = body, to
}

// getRouting serves the routing config, with the threshold in effect.
func (a *api) getRouting(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, a.routing(r.Context()))
}

// setRouting replaces the routing config. Each class is empty or a
// "<provider>/<model>" of a known provider; the threshold, when sent, is
// positive.
func (a *api) setRouting(w http.ResponseWriter, r *http.Request) {
	var b struct {
		routingConfig
		LongContextThreshold *int64 `json:"longContextThreshold"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		writeError(w, http.StatusBadRequest, "bad json")
		return
	}
	cfg := b.routingConfig
	cfg.LongContextThreshold = defaultLongContextThreshold
	if b.LongContextThreshold != nil {
		if *b.LongContextThreshold <= 0 {
			writeError(w, http.StatusBadRequest, "longContextThreshold is a positive number of tokens")
			return
		}
		cfg.LongContextThreshold = *b.LongContextThreshold
	}
	for _, class := range []string{classBackground, classThink, classLongContext, classWebSearch, classImage} {
		if m := cfg.target(class); m != "" && !a.validRouteModel(m) {
			writeError(w, http.StatusBadRequest, class+" is \"<provider>/<model>\" of a known provider")
			return
		}
	}
	raw, _ := json.Marshal(cfg)
	if err := a.store.SetSetting(routingKey, string(raw)); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot save")
		return
	}
	writeJSON(w, cfg)
}

// validRouteModel reports whether m names a known provider and a model id
// with no whitespace.
func (a *api) validRouteModel(m string) bool {
	prov, model := a.splitModel(m)
	return prov != "" && model != "" && !strings.ContainsAny(model, " \t\r\n")
}
