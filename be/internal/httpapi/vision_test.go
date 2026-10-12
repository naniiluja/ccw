package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naniiluja/ccw/internal/store"
)

// visionUpstream records the raw body each model receives. The model "vision"
// describes an image as visionSaid, or fails with status when set.
type visionUpstream struct {
	mu     sync.Mutex
	bodies map[string][]string
	status int
	delay  time.Duration
}

const visionSaid = "a red cat on a sofa"

func (u *visionUpstream) start(t *testing.T) string {
	t.Helper()
	u.bodies = map[string][]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b struct{ Model string }
		json.Unmarshal(raw, &b)
		u.mu.Lock()
		u.bodies[b.Model] = append(u.bodies[b.Model], string(raw))
		status, delay := u.status, u.delay
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if b.Model == "vision" {
			time.Sleep(delay)
			if status != 0 {
				w.WriteHeader(status)
				io.WriteString(w, `{"error":{"message":"vision down"}}`)
				return
			}
			io.WriteString(w, `{"id":"x","object":"chat.completion","model":"vision","choices":[{"index":0,"message":{"role":"assistant","content":"`+visionSaid+`"},"finish_reason":"stop"}]}`)
			return
		}
		io.WriteString(w, `{"id":"x","object":"chat.completion","model":"`+b.Model+`","choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (u *visionUpstream) got(model string) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.bodies[model]
}

func visionEnv(t *testing.T, cfg string, u *visionUpstream) (*api, http.Handler) {
	t.Helper()
	url := u.start(t)
	s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	t.Cleanup(func() { s.Close() })
	s.CreateConnection("groq", "g", "kg")
	if cfg != "" {
		if err := s.SetSetting(visionKey, cfg); err != nil {
			t.Fatal(err)
		}
	}
	return newServer(s, map[string]string{"groq": url}, authConfig())
}

const visionCfg = `{"model":"groq/vision","noVision":["groq/textonly"]}`

func anthropicImage(data string) string {
	return `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + data + `"}}`
}

func chatBody(model string, blocks ...string) string {
	parts := append([]string{`{"type":"text","text":"what is this"}`}, blocks...)
	return `{"model":"` + model + `","messages":[{"role":"user","content":[` + strings.Join(parts, ",") + `]}]}`
}

func TestVisionFusionMatrix(t *testing.T) {
	const tag = "PIXELDATA"
	imgURL := `{"type":"image_url","image_url":{"url":"data:image/png;base64,` + tag + `"}}`
	toolResult := `{"type":"tool_result","tool_use_id":"t1","content":[` + anthropicImage(tag) + `]}`
	many := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = anthropicImage(tag)
		}
		return out
	}
	cases := []struct {
		name, cfg, body string
		vision          int  // calls the describing model should get
		fused           bool // the target's body carries the description
		imageGone       bool // the target's body has no image bytes
	}{
		{"no image", visionCfg, chatBody("groq/textonly"), 0, false, true},
		{"one anthropic image", visionCfg, chatBody("groq/textonly", anthropicImage(tag)), 1, true, true},
		{"one openai image_url", visionCfg, chatBody("groq/textonly", imgURL), 1, true, true},
		{"image inside a tool_result", visionCfg, chatBody("groq/textonly", toolResult), 1, true, true},
		{"images exactly at the limit", visionCfg, chatBody("groq/textonly", many(maxVisionImages)...), maxVisionImages, true, true},
		{"images over the limit are left alone", visionCfg, chatBody("groq/textonly", many(maxVisionImages+1)...), 0, false, false},
		{"image too large is left alone", visionCfg, chatBody("groq/textonly", anthropicImage(strings.Repeat("A", maxVisionImageBytes+1))), 0, false, false},
		{"target can read images", visionCfg, chatBody("groq/seeing", anthropicImage(tag)), 0, false, false},
		{"vision model not configured", `{"noVision":["groq/textonly"]}`, chatBody("groq/textonly", anthropicImage(tag)), 0, false, false},
		{"no config at all", "", chatBody("groq/textonly", anthropicImage(tag)), 0, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := &visionUpstream{}
			_, h := visionEnv(t, c.cfg, u)
			rec := sendAs(h, "POST", "/v1/chat/completions", c.body, authConfig().APIToken)
			if rec.Code != 200 {
				t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
			}
			if n := len(u.got("vision")); n != c.vision {
				t.Errorf("describing model calls = %d, want %d", n, c.vision)
			}
			target := "textonly"
			if strings.Contains(c.body, "groq/seeing") {
				target = "seeing"
			}
			bodies := u.got(target)
			if len(bodies) != 1 {
				t.Fatalf("target calls = %d, want 1", len(bodies))
			}
			if got := strings.Contains(bodies[0], visionSaid); got != c.fused {
				t.Errorf("description in target body = %v, want %v", got, c.fused)
			}
			if got := !strings.Contains(bodies[0], tag) && !strings.Contains(bodies[0], "AAAAAAAA"); got != c.imageGone {
				t.Errorf("image gone from target body = %v, want %v", got, c.imageGone)
			}
		})
	}
}

func TestVisionFailureKeepsTheRequest(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		delay  time.Duration
	}{{"5xx", 503, 0}, {"timeout", 0, 400 * time.Millisecond}} {
		t.Run(c.name, func(t *testing.T) {
			u := &visionUpstream{status: c.status, delay: c.delay}
			a, h := visionEnv(t, visionCfg, u)
			a.visionTimeout = 50 * time.Millisecond
			body := chatBody("groq/textonly", anthropicImage("PIXELDATA"))
			rec := sendAs(h, "POST", "/v1/chat/completions", body, authConfig().APIToken)
			if rec.Code != 200 {
				t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
			}
			bodies := u.got("textonly")
			if len(bodies) != 1 || !strings.Contains(bodies[0], "PIXELDATA") || strings.Contains(bodies[0], visionSaid) {
				t.Errorf("the request was not kept as sent: %v", bodies)
			}
		})
	}
}

func TestVisionConfigRoundTripAndValidation(t *testing.T) {
	_, h := visionEnv(t, "", &visionUpstream{})
	tok := authConfig().APIToken
	for _, bad := range []string{`{"model":"nope/x"}`, `{"model":"vision"}`, `{"noVision":["x y"]}`, `{"model":"groq/vision","extra":1}`, `{`} {
		if rec := sendAs(h, "POST", "/api/vision", bad, tok); rec.Code != 400 {
			t.Errorf("POST %s: code=%d, want 400", bad, rec.Code)
		}
	}
	if rec := sendAs(h, "POST", "/api/vision", visionCfg, tok); rec.Code != 200 {
		t.Fatalf("POST: code=%d %s", rec.Code, rec.Body.String())
	}
	rec := sendAs(h, "GET", "/api/vision", "", tok)
	var got visionConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Model != "groq/vision" || len(got.NoVision) != 1 || got.NoVision[0] != "groq/textonly" {
		t.Errorf("GET = %s (%v)", rec.Body.String(), err)
	}
}

func TestVisionRoutesNeedAdminToWrite(t *testing.T) {
	s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	defer s.Close()
	cfg := authConfig()
	a, h := newServer(s, nil, cfg)
	k, _ := s.CreateAPIKey("laptop", nil)
	if rec := sendAs(h, "POST", "/api/vision", visionCfg, k.Key); rec.Code != http.StatusForbidden {
		t.Errorf("POST with a dashboard key: code=%d, want 403", rec.Code)
	}
	if a.vision(context.Background()).Model != "" {
		t.Error("a dashboard key set the vision config")
	}
	if rec := sendAs(h, "GET", "/api/vision", "", k.Key); rec.Code != 200 {
		t.Errorf("GET with a dashboard key: code=%d, want 200", rec.Code)
	}
}
