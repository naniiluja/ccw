package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/naniiluja/ccw/internal/store"
)

// Vision fusion lets a request that carries images reach a model that cannot
// read them. The admin names a describing model and the models that cannot
// read images; before such a model is called, ccw asks the describing model
// for a description of each image and puts the text in the request in place of
// the image. The config lives in the settings table under visionKey as JSON:
//
//	{"model":"groq/llama-4-scout","noVision":["groq/llama-3.3-70b-versatile"]}
//
// Which models read images is not known from the catalog, so the list is
// explicit and nothing is guessed from a model's name.

// visionKey is the settings key that holds the vision config.
const visionKey = "vision"

const (
	// maxVisionImages is how many images one request may carry for fusion; a
	// request with more is sent as it is.
	maxVisionImages = 4
	// maxVisionImageBytes bounds one image's data, as the length of its
	// base64 text or URL.
	maxVisionImageBytes = 4 << 20
	// maxVisionList bounds the models that cannot read images.
	maxVisionList = 100
	// maxDescription bounds one description kept in a request.
	maxDescription = 4000
	// defaultVisionTimeout bounds all the describing calls of one request.
	defaultVisionTimeout = 60 * time.Second
)

// visionSkipKey marks the describing call itself, so it is never fused again.
type visionSkipKey struct{}

// visionConfig is the stored vision config.
type visionConfig struct {
	Model    string   `json:"model"`
	NoVision []string `json:"noVision"`
}

// vision reads the stored config; a missing or broken one fuses nothing.
func (a *api) vision(ctx context.Context) visionConfig {
	c := visionConfig{NoVision: []string{}}
	if v, _ := a.store.GetSetting(visionKey); v != "" {
		if err := json.Unmarshal([]byte(v), &c); err != nil {
			a.logFor(ctx).Warn("proxy.vision.config.bad", "err", err)
			return visionConfig{NoVision: []string{}}
		}
	}
	if c.NoVision == nil {
		c.NoVision = []string{}
	}
	return c
}

// getVision serves the vision config.
func (a *api) getVision(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, a.vision(r.Context()))
}

// setVision replaces the vision config. The describing model is empty or a
// "<provider>/<model>" of a known provider; each listed model is a non-empty
// id without whitespace.
func (a *api) setVision(w http.ResponseWriter, r *http.Request) {
	var cfg visionConfig
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "bad json")
		return
	}
	if cfg.Model != "" && !a.validRouteModel(cfg.Model) {
		writeError(w, http.StatusBadRequest, "model is \"<provider>/<model>\" of a known provider")
		return
	}
	if len(cfg.NoVision) > maxVisionList {
		writeError(w, http.StatusBadRequest, "too many models in noVision")
		return
	}
	seen := map[string]bool{}
	list := []string{}
	for _, m := range cfg.NoVision {
		if m == "" || len(m) > 200 || strings.ContainsAny(m, " \t\r\n") {
			writeError(w, http.StatusBadRequest, "noVision holds model ids without whitespace")
			return
		}
		if !seen[m] {
			seen[m] = true
			list = append(list, m)
		}
	}
	cfg.NoVision = list
	raw, _ := json.Marshal(cfg)
	if err := a.store.SetSetting(visionKey, string(raw)); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot save")
		return
	}
	writeJSON(w, cfg)
}

// cannotSee reports whether the request's model is listed as unable to read
// images, by the name the caller used or by "<provider>/<model>" of a target.
func (c visionConfig) cannotSee(model string, targets []store.Connection) bool {
	for _, m := range c.NoVision {
		if m == model {
			return true
		}
		for _, t := range targets {
			if m == t.Provider+"/"+model {
				return true
			}
		}
	}
	return false
}

// fuseVision replaces the images of a request with descriptions when its model
// cannot read images and a describing model is set. Any trouble leaves the
// request as it was: the main call must not fail for a description.
func (a *api) fuseVision(r *http.Request, req *v1Request, targets []store.Connection) {
	if r.Context().Value(visionSkipKey{}) != nil {
		return
	}
	cfg := a.vision(r.Context())
	if cfg.Model == "" || !cfg.cannotSee(req.model, targets) {
		return
	}
	var urls []string
	collect := func(u string) (json.RawMessage, bool) {
		urls = append(urls, u)
		return nil, false
	}
	if _, ok := mapImages(req.body, collect); !ok || len(urls) == 0 {
		return
	}
	log := a.logFor(r.Context())
	if len(urls) > maxVisionImages {
		log.Info("proxy.vision.skip", "reason", "too many images", "images", len(urls))
		return
	}
	for _, u := range urls {
		if len(u) > maxVisionImageBytes {
			log.Info("proxy.vision.skip", "reason", "image too large", "images", len(urls))
			return
		}
	}
	timeout := a.visionTimeout
	if timeout <= 0 {
		timeout = defaultVisionTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	log.Info("proxy.vision.start", "model", cfg.Model, "images", len(urls))
	start := time.Now()
	texts := make([]string, len(urls))
	for i, u := range urls {
		text, err := a.describeImage(ctx, cfg.Model, u)
		if err != nil {
			log.Warn("proxy.vision.fail", "model", cfg.Model, "images", len(urls), "done", i, "duration_ms", time.Since(start).Milliseconds(), "err", err)
			return
		}
		texts[i] = text
	}
	next := 0
	body, ok := mapImages(req.body, func(string) (json.RawMessage, bool) {
		blk, _ := json.Marshal(map[string]string{"type": "text", "text": "[Image description: " + texts[next] + "]"})
		next++
		return blk, true
	})
	if !ok {
		log.Warn("proxy.vision.fail", "model", cfg.Model, "images", len(urls), "duration_ms", time.Since(start).Milliseconds(), "err", "cannot rewrite the request")
		return
	}
	req.body = body
	log.Info("proxy.vision.done", "model", cfg.Model, "images", len(urls), "duration_ms", time.Since(start).Milliseconds())
}

// describeImage asks the describing model, through ccw's own /v1 path, what an
// image shows. url is a URL or a data URL.
func (a *api) describeImage(ctx context.Context, model, url string) (string, error) {
	body, _ := json.Marshal(map[string]any{"model": model, "max_tokens": 600,
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]string{"type": "text", "text": "Describe this image in detail for someone who cannot see it. Transcribe any visible text exactly."},
			map[string]any{"type": "image_url", "image_url": map[string]string{"url": url}},
		}}}})
	ctx = context.WithValue(ctx, visionSkipKey{}, true)
	req := withPrincipal(httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(body)), ccwJob)
	req.SetPathValue("path", "chat/completions")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	a.v1(rec, req)
	if rec.Code != http.StatusOK {
		return "", &visionError{status: rec.Code}
	}
	raw, _ := io.ReadAll(rec.Body)
	var d struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &d) != nil || len(d.Choices) == 0 {
		return "", &visionError{status: rec.Code, empty: true}
	}
	text := strings.TrimSpace(d.Choices[0].Message.Content)
	if text == "" {
		return "", &visionError{status: rec.Code, empty: true}
	}
	if len(text) > maxDescription {
		text = text[:maxDescription]
	}
	return text, nil
}

// visionError is a describing call that gave no description. It never carries
// the answer's text.
type visionError struct {
	status int
	empty  bool
}

func (e *visionError) Error() string {
	if e.empty {
		return "the describing model gave no description"
	}
	return "the describing model answered with an error status " + http.StatusText(e.status)
}

// mapImages walks a request body's messages, and the tool results inside
// them, calling fn with the URL of each image block in order. When fn returns
// ok, its block takes the image's place. The returned body is the rewritten one,
// or the input when nothing was replaced; ok is false when the body is not a
// request ccw can read.
func mapImages(body []byte, fn func(url string) (json.RawMessage, bool)) ([]byte, bool) {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return body, false
	}
	var msgs []map[string]json.RawMessage
	if json.Unmarshal(top["messages"], &msgs) != nil {
		return body, false
	}
	changed := false
	for _, m := range msgs {
		if c, ch := mapBlocks(m["content"], fn); ch {
			m["content"], changed = c, true
		}
	}
	if !changed {
		return body, true
	}
	top["messages"], _ = json.Marshal(msgs)
	out, err := json.Marshal(top)
	return out, err == nil
}

// mapBlocks applies fn to the image blocks of one content value. A content
// that is not an array holds no block.
func mapBlocks(content json.RawMessage, fn func(string) (json.RawMessage, bool)) (json.RawMessage, bool) {
	if !bytes.HasPrefix(bytes.TrimSpace(content), []byte("[")) {
		return content, false
	}
	var blocks []json.RawMessage
	if json.Unmarshal(content, &blocks) != nil {
		return content, false
	}
	changed := false
	for i, raw := range blocks {
		var blk map[string]json.RawMessage
		if json.Unmarshal(raw, &blk) != nil {
			continue
		}
		var typ string
		json.Unmarshal(blk["type"], &typ)
		switch typ {
		case "image", "image_url", "input_image":
			if u := imageURL(typ, blk); u != "" {
				if repl, ok := fn(u); ok {
					blocks[i], changed = repl, true
				}
			}
		case "tool_result":
			if c, ch := mapBlocks(blk["content"], fn); ch {
				blk["content"] = c
				blocks[i], _ = json.Marshal(blk)
				changed = true
			}
		}
	}
	if !changed {
		return content, false
	}
	out, _ := json.Marshal(blocks)
	return out, true
}

// imageURL reads an image block as a URL, a data URL for inline data, "" when
// the block has none that can be sent on.
func imageURL(typ string, blk map[string]json.RawMessage) string {
	if typ == "image" {
		var src struct {
			Type      string `json:"type"`
			MediaType string `json:"media_type"`
			Data      string `json:"data"`
			URL       string `json:"url"`
		}
		if json.Unmarshal(blk["source"], &src) != nil {
			return ""
		}
		if src.Type == "url" {
			return src.URL
		}
		if src.Data == "" {
			return ""
		}
		mt := src.MediaType
		if mt == "" {
			mt = "image/png"
		}
		return "data:" + mt + ";base64," + src.Data
	}
	var s string
	if json.Unmarshal(blk["image_url"], &s) == nil {
		return s
	}
	var o struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(blk["image_url"], &o) == nil {
		return o.URL
	}
	return ""
}
