package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/naniiluja/ccw/internal/store"
	"github.com/naniiluja/ccw/internal/translate"
)

// bodyOfTokens is a Messages body whose estimate is exactly n tokens, counting
// the frame around the user text, as translate.EstimateTokens measures it.
func bodyOfTokens(t *testing.T, n int64) []byte {
	t.Helper()
	base := `{"model":"m","max_tokens":10,"messages":[{"role":"user","content":""}]}`
	fixed := translate.EstimateTokens([]byte(base))
	if n < fixed {
		t.Fatalf("cannot build a body of %d tokens, the frame alone is %d", n, fixed)
	}
	// Four characters are one token; the frame's own text is "user".
	text := strings.Repeat("a", int((n-fixed)*4))
	body := `{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"` + text + `"}]}`
	if got := translate.EstimateTokens([]byte(body)); got != n {
		t.Fatalf("body estimate = %d, want %d", got, n)
	}
	return []byte(body)
}

func TestRoutingClassifiesARequest(t *testing.T) {
	const threshold = 5000
	plain := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	thinking := `{"model":"m","thinking":{"type":"enabled","budget_tokens":2000},"messages":[{"role":"user","content":"hi"}]}`
	adaptive := `{"model":"m","thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"hi"}]}`
	thinkingOff := `{"model":"m","thinking":{"type":"disabled"},"messages":[{"role":"user","content":"hi"}]}`
	search := `{"model":"m","tools":[{"type":"web_search_20250305","name":"web_search"}],"messages":[{"role":"user","content":"hi"}]}`
	image := `{"model":"m","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]}]}`
	imageURL := `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://x/y.png"}}]}]}`
	thinkingAndImage := `{"model":"m","thinking":{"type":"enabled","budget_tokens":2000},"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]}]}`
	searchAndImage := `{"model":"m","tools":[{"type":"web_search_20250305","name":"web_search"}],"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]}]}`

	thinkingAndSearch := `{"model":"m","thinking":{"type":"adaptive"},"tools":[{"type":"web_search_20250305","name":"web_search"}],"messages":[{"role":"user","content":"hi"}]}`
	adaptiveAt := func(effort string) string {
		return `{"model":"m","thinking":{"type":"adaptive"},"output_config":{"effort":"` + effort + `"},"messages":[{"role":"user","content":"hi"}]}`
	}

	cases := []struct {
		name, header, body string
		want               string
	}{
		{"header absent, plain body", "", plain, ""},
		{"header main falls through to the body", "main", plain, ""},
		{"header subagent falls through to the body", "subagent", thinking, classThink},
		{"header auxiliary is background", "auxiliary", plain, classBackground},
		{"header compaction is background", "compaction", plain, classBackground},
		{"header auxiliary wins over thinking", "auxiliary", thinking, classBackground},
		{"header in another case still counts", "Compaction", plain, classBackground},
		{"unknown header falls through to the body", "mystery", plain, ""},
		{"unknown header with thinking", "mystery", thinking, classThink},
		{"thinking enabled", "", thinking, classThink},
		{"thinking adaptive", "", adaptive, classThink},
		{"thinking disabled is no class", "", thinkingOff, ""},
		{"adaptive at medium effort is no class", "main", adaptiveAt("medium"), ""},
		{"adaptive at low effort is no class", "", adaptiveAt("low"), ""},
		{"adaptive at high effort", "", adaptiveAt("high"), classThink},
		{"adaptive at xhigh effort", "", adaptiveAt("xhigh"), classThink},
		{"an image wins over thinking", "", thinkingAndImage, classImage},
		{"web search wins over thinking", "", thinkingAndSearch, classWebSearch},
		{"web search tool", "", search, classWebSearch},
		{"web search wins over an image", "", searchAndImage, classWebSearch},
		{"image block", "", image, classImage},
		{"image_url block", "", imageURL, classImage},
		{"one token below the threshold", "", string(bodyOfTokens(t, threshold-1)), ""},
		{"exactly at the threshold", "", string(bodyOfTokens(t, threshold)), ""},
		{"one token above the threshold", "", string(bodyOfTokens(t, threshold+1)), classLongContext},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := http.Header{}
			if c.header != "" {
				h.Set(requestClassHeader, c.header)
			}
			if got := classify(h, []byte(c.body), threshold); got != c.want {
				t.Errorf("classify = %q, want %q", got, c.want)
			}
		})
	}
}

func TestRoutingLongContextWinsOverSearchAndImage(t *testing.T) {
	long := string(bodyOfTokens(t, 6000))
	withSearch := strings.Replace(long, `"messages"`, `"tools":[{"type":"web_search_20250305","name":"web_search"}],"messages"`, 1)
	if got := classify(http.Header{}, []byte(withSearch), 5000); got != classLongContext {
		t.Errorf("classify = %q, want %q", got, classLongContext)
	}
}

// routingEnv is a server with auth on, a groq and a cerebras account, and the
// routing config cfg stored.
func routingEnv(t *testing.T, cfg string) (*api, http.Handler, *store.Store) {
	t.Helper()
	s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	t.Cleanup(func() { s.Close() })
	s.CreateConnection("groq", "g", "kg")
	if cfg != "" {
		if err := s.SetSetting(routingKey, cfg); err != nil {
			t.Fatal(err)
		}
	}
	a, h := newServer(s, nil, authConfig())
	return a, h, s
}

func TestRoutingRewritesTheModel(t *testing.T) {
	full := `{"background":"groq/llama-3.1-8b-instant","think":"groq/qwen-qwq","longContext":"groq/long","webSearch":"groq/search","image":"groq/vision","longContextThreshold":1000}`
	thinking := `{"model":"claude-sonnet-4-6","max_tokens":10,"thinking":{"type":"enabled","budget_tokens":2000},"messages":[{"role":"user","content":"hi"}]}`
	plain := `{"model":"claude-sonnet-4-6","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	explicit := `{"model":"groq/llama-3.3-70b-versatile","max_tokens":10,"thinking":{"type":"enabled","budget_tokens":2000},"messages":[{"role":"user","content":"hi"}]}`
	cases := []struct {
		name, cfg, header, body, want string
	}{
		{"empty config keeps the model", "", "", thinking, "claude-sonnet-4-6"},
		{"empty object keeps the model", `{}`, "", thinking, "claude-sonnet-4-6"},
		{"a class with no mapping keeps the model", `{"background":"groq/small"}`, "", thinking, "claude-sonnet-4-6"},
		{"no class keeps the model", full, "", plain, "claude-sonnet-4-6"},
		{"think maps", full, "", thinking, "groq/qwen-qwq"},
		{"background from the header", full, "auxiliary", plain, "groq/llama-3.1-8b-instant"},
		{"a model naming its provider stays", full, "", explicit, "groq/llama-3.3-70b-versatile"},
		{"a model naming its provider stays for background too", full, "compaction", explicit, "groq/llama-3.3-70b-versatile"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, _, _ := routingEnv(t, c.cfg)
			r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(c.body))
			if c.header != "" {
				r.Header.Set(requestClassHeader, c.header)
			}
			req := v1Request{body: []byte(c.body), original: []byte(c.body)}
			req.model, _ = bodyModel(req.body)
			a.routeByClass(r, &req)
			if req.model != c.want {
				t.Errorf("model = %q, want %q", req.model, c.want)
			}
			if m, _ := bodyModel(req.body); m != c.want {
				t.Errorf("body model = %q, want %q", m, c.want)
			}
			if string(req.original) != c.body {
				t.Error("the client's original body changed")
			}
		})
	}
}

func TestRoutingAppliesBeforeTheAccountIsPicked(t *testing.T) {
	var got string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Model string }
		json.NewDecoder(r.Body).Decode(&b)
		got = b.Model
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"x","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer up.Close()
	s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	defer s.Close()
	s.CreateConnection("groq", "g", "kg")
	s.SetSetting(routingKey, `{"background":"groq/llama-3.1-8b-instant"}`)
	h := NewWithAuth(s, map[string]string{"groq": up.URL}, authConfig())
	req := loopbackRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"some-bare-model","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer machine-tok")
	req.Header.Set(requestClassHeader, "auxiliary")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || got != "llama-3.1-8b-instant" {
		t.Fatalf("code=%d upstream model=%q body=%s, want 200 and llama-3.1-8b-instant", rec.Code, got, rec.Body.String())
	}
}

func TestRoutingAPIStoresAndServesTheConfig(t *testing.T) {
	_, h, _ := routingEnv(t, "")
	rec := sendAs(h, "GET", "/api/routing", "", "machine-tok")
	var empty routingConfig
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &empty) != nil {
		t.Fatalf("GET empty = %d %s", rec.Code, rec.Body.String())
	}
	if empty.Think != "" || empty.LongContextThreshold != defaultLongContextThreshold {
		t.Errorf("empty config = %+v, want no mapping and the default threshold", empty)
	}
	in := `{"background":"groq/small","think":"groq/think","longContext":"groq/long","webSearch":"groq/search","image":"groq/vision","longContextThreshold":5000}`
	if rec := sendAs(h, "POST", "/api/routing", in, "machine-tok"); rec.Code != 200 {
		t.Fatalf("POST = %d %s", rec.Code, rec.Body.String())
	}
	rec = sendAs(h, "GET", "/api/routing", "", "machine-tok")
	var got routingConfig
	json.Unmarshal(rec.Body.Bytes(), &got)
	want := routingConfig{Background: "groq/small", Think: "groq/think", LongContext: "groq/long", WebSearch: "groq/search", Image: "groq/vision", LongContextThreshold: 5000}
	if got != want {
		t.Errorf("GET after POST = %+v, want %+v", got, want)
	}
}

func TestRoutingAPIRefusesBadInput(t *testing.T) {
	cases := []struct{ name, body string }{
		{"not json", `{`},
		{"zero threshold", `{"longContextThreshold":0}`},
		{"negative threshold", `{"longContextThreshold":-1}`},
		{"a model without a provider", `{"think":"qwen-qwq"}`},
		{"an unknown provider", `{"think":"nosuch/qwen"}`},
		{"an empty model after the provider", `{"image":"groq/"}`},
		{"a model with a space", `{"background":"groq/a b"}`},
		{"an unknown field", `{"thinkk":"groq/x"}`},
		{"too large", `{"think":"groq/` + strings.Repeat("a", 1<<17) + `"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, h, s := routingEnv(t, "")
			if rec := sendAs(h, "POST", "/api/routing", c.body, "machine-tok"); rec.Code != http.StatusBadRequest {
				t.Errorf("code = %d %s, want 400", rec.Code, rec.Body.String())
			}
			if v, _ := s.GetSetting(routingKey); v != "" {
				t.Errorf("a refused config was stored: %s", v)
			}
		})
	}
}

func TestRoutingAPIRefusesADashboardKey(t *testing.T) {
	_, h, s := routingEnv(t, "")
	k, err := s.CreateAPIKey("laptop", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rec := sendAs(h, "POST", "/api/routing", `{"think":"groq/x"}`, k.Key); rec.Code != http.StatusForbidden {
		t.Errorf("POST with a dashboard key = %d, want 403", rec.Code)
	}
	if v, _ := s.GetSetting(routingKey); v != "" {
		t.Errorf("a dashboard key stored a config: %s", v)
	}
	if rec := sendAs(h, "GET", "/api/routing", "", k.Key); rec.Code != 200 {
		t.Errorf("GET with a dashboard key = %d, want 200", rec.Code)
	}
}

func TestRoutingRoutesAreInTheOpenAPIDoc(t *testing.T) {
	_, h, _ := routingEnv(t, "")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackRequest("GET", "/openapi.json", nil))
	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &doc) != nil {
		t.Fatalf("GET /openapi.json = %d", rec.Code)
	}
	for _, m := range []string{"get", "post"} {
		if doc.Paths["/api/routing"][m] == nil {
			t.Errorf("the document lacks %s /api/routing", m)
		}
	}
}
