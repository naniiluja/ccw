package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/naniiluja/ccw/internal/store"
)

// modelUpstream answers by the model the request names and records the order.
type modelUpstream struct {
	mu     sync.Mutex
	calls  []string
	status map[string]int
	retry  map[string]string
}

func (u *modelUpstream) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b struct{ Model string }
		json.Unmarshal(raw, &b)
		u.mu.Lock()
		u.calls = append(u.calls, b.Model)
		code, retry := u.status[b.Model], u.retry[b.Model]
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if retry != "" {
			w.Header().Set("Retry-After", retry)
		}
		if code != 0 && code != http.StatusOK {
			w.WriteHeader(code)
			fmt.Fprintf(w, `{"error":{"message":"%s answered %d"}}`, b.Model, code)
			return
		}
		fmt.Fprintf(w, `{"id":"x","object":"chat.completion","model":"%s","choices":[{"index":0,"message":{"role":"assistant","content":"from %s"},"finish_reason":"stop"}]}`, b.Model, b.Model)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (u *modelUpstream) seen() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	// A 429 makes ccw send one more call that names no model (a quota probe);
	// it is not a request for a model, so it is left out of the order.
	var out []string
	for _, c := range u.calls {
		if c != "" {
			out = append(out, c)
		}
	}
	return out
}

// fallbackEnv is a server with one groq account and the fallback config cfg.
func fallbackEnv(t *testing.T, cfg string, u *modelUpstream, off ...string) (*api, http.Handler, *store.Store) {
	t.Helper()
	url := u.start(t)
	s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	t.Cleanup(func() { s.Close() })
	s.CreateConnection("groq", "g", "kg")
	if cfg != "" {
		if err := s.SetSetting(fallbackKey, cfg); err != nil {
			t.Fatal(err)
		}
	}
	if len(off) > 0 {
		s.SyncModels("groq", off, false, func(string) bool { return true })
		s.SetModelsActive("groq", off, false)
	}
	a, h := newServer(s, map[string]string{"groq": url}, authConfig())
	return a, h, s
}

func TestFallbackChainMatrix(t *testing.T) {
	const ask = `{"model":"groq/ma","messages":[{"role":"user","content":"hi"}]}`
	five := `{"groq/ma":["groq/m1","groq/m2","groq/m3","groq/m4","groq/m5"]}`
	cases := []struct {
		name, cfg string
		status    map[string]int
		off       []string
		code      int
		calls     []string
		answer    string // substring of the body, "" to skip
	}{
		{"no config keeps the error", "", map[string]int{"ma": 503}, nil, 503, []string{"ma"}, ""},
		{"empty chain keeps the error", `{"groq/ma":[]}`, map[string]int{"ma": 503}, nil, 503, []string{"ma"}, ""},
		{"one element, source healthy, never used", `{"groq/ma":["groq/mb"]}`, nil, nil, 200, []string{"ma"}, "from ma"},
		{"one element, source 503, target 200", `{"groq/ma":["groq/mb"]}`, map[string]int{"ma": 503}, nil, 200, []string{"ma", "mb"}, "from mb"},
		{"source 500 falls back", `{"groq/ma":["groq/mb"]}`, map[string]int{"ma": 500}, nil, 200, []string{"ma", "mb"}, "from mb"},
		{"source 429 falls back", `{"groq/ma":["groq/mb"]}`, map[string]int{"ma": 429}, nil, 200, []string{"ma", "mb"}, "from mb"},
		{"loop A to B to A tries each once", `{"groq/ma":["groq/mb","groq/ma"],"groq/mb":["groq/ma"]}`, map[string]int{"ma": 503, "mb": 503}, nil, 503, []string{"ma", "mb"}, ""},
		{"chains are not followed transitively", `{"groq/ma":["groq/mb"],"groq/mb":["groq/mc"]}`, map[string]int{"ma": 503, "mb": 503}, nil, 503, []string{"ma", "mb"}, ""},
		{"depth exactly at the limit reaches the last", five, map[string]int{"ma": 503, "m1": 503, "m2": 503, "m3": 503, "m4": 503}, nil, 200, []string{"ma", "m1", "m2", "m3", "m4", "m5"}, "from m5"},
		{"depth over the limit ignores the extra", `{"groq/ma":["groq/m1","groq/m2","groq/m3","groq/m4","groq/m5","groq/m6"]}`, map[string]int{"ma": 503, "m1": 503, "m2": 503, "m3": 503, "m4": 503, "m5": 503}, nil, 503, []string{"ma", "m1", "m2", "m3", "m4", "m5"}, ""},
		{"a target switched off is skipped", `{"groq/ma":["groq/mb","groq/mc"]}`, map[string]int{"ma": 503}, []string{"mb"}, 200, []string{"ma", "mc"}, "from mc"},
		{"every target switched off keeps the source error", `{"groq/ma":["groq/mb"]}`, map[string]int{"ma": 503}, []string{"mb"}, 503, []string{"ma"}, ""},
		{"400 does not fall back", `{"groq/ma":["groq/mb"]}`, map[string]int{"ma": 400}, nil, 400, []string{"ma"}, ""},
		{"401 does not fall back", `{"groq/ma":["groq/mb"]}`, map[string]int{"ma": 401}, nil, 401, []string{"ma"}, ""},
		{"403 does not fall back", `{"groq/ma":["groq/mb"]}`, map[string]int{"ma": 403}, nil, 403, []string{"ma"}, ""},
		{"404 does not fall back", `{"groq/ma":["groq/mb"]}`, map[string]int{"ma": 404}, nil, 404, []string{"ma"}, ""},
		{"the last target's error is relayed", `{"groq/ma":["groq/mb"]}`, map[string]int{"ma": 503, "mb": 503}, nil, 503, []string{"ma", "mb"}, "mb answered 503"},
		{"a target's business error is relayed", `{"groq/ma":["groq/mb"]}`, map[string]int{"ma": 503, "mb": 400}, nil, 400, []string{"ma", "mb"}, "mb answered 400"},
		{"a broken config keeps the error", `not json`, map[string]int{"ma": 503}, nil, 503, []string{"ma"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := &modelUpstream{status: c.status}
			_, h, _ := fallbackEnv(t, c.cfg, u, c.off...)
			rec := postV1As(h, "machine-tok", ask)
			if rec.Code != c.code {
				t.Errorf("code = %d, want %d, body %s", rec.Code, c.code, rec.Body.String())
			}
			if got := u.seen(); !reflect.DeepEqual(got, c.calls) {
				t.Errorf("upstream calls = %v, want %v", got, c.calls)
			}
			if c.answer != "" && !strings.Contains(rec.Body.String(), c.answer) {
				t.Errorf("body = %s, want it to hold %q", rec.Body.String(), c.answer)
			}
		})
	}
}

func TestFallbackShowsTheModelThatAnswered(t *testing.T) {
	u := &modelUpstream{status: map[string]int{"ma": 503}}
	_, h, _ := fallbackEnv(t, `{"groq/ma":["groq/mb"]}`, u)
	rec := postV1As(h, "machine-tok", `{"model":"groq/ma","messages":[{"role":"user","content":"hi"}]}`)
	var out struct{ Model string }
	if json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Model != "groq/mb" {
		t.Errorf("model = %q (body %s), want groq/mb, the one that answered", out.Model, rec.Body.String())
	}
}

func TestFallbackSkipsAParkedModelWithoutACall(t *testing.T) {
	u := &modelUpstream{status: map[string]int{"ma": 429}, retry: map[string]string{"ma": "30"}}
	_, h, _ := fallbackEnv(t, `{"groq/ma":["groq/mb"]}`, u)
	for i := 0; i < 2; i++ {
		if rec := postV1As(h, "machine-tok", `{"model":"groq/ma","messages":[]}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), "from mb") {
			t.Fatalf("call %d: code=%d body=%s, want 200 from mb", i, rec.Code, rec.Body.String())
		}
	}
	if got, want := u.seen(), []string{"ma", "mb", "mb"}; !reflect.DeepEqual(got, want) {
		t.Errorf("upstream calls = %v, want %v (the parked model is not called again)", got, want)
	}
}

func TestFallbackAPIStoresAndServesTheChains(t *testing.T) {
	_, h, _ := fallbackEnv(t, "", &modelUpstream{})
	rec := sendAs(h, "GET", "/api/fallback", "", "machine-tok")
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Fatalf("GET empty = %d %s, want 200 {}", rec.Code, rec.Body.String())
	}
	body := `{"groq/ma":["groq/mb","groq/mc"],"claude-sonnet-4-6":["groq/mb"],"groq/gone":[]}`
	if rec := sendAs(h, "POST", "/api/fallback", body, "machine-tok"); rec.Code != 200 {
		t.Fatalf("POST = %d %s", rec.Code, rec.Body.String())
	}
	rec = sendAs(h, "GET", "/api/fallback", "", "machine-tok")
	var got map[string][]string
	json.Unmarshal(rec.Body.Bytes(), &got)
	want := map[string][]string{"groq/ma": {"groq/mb", "groq/mc"}, "claude-sonnet-4-6": {"groq/mb"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GET = %v, want %v (an empty chain is dropped)", got, want)
	}
}

func TestFallbackAPIRefusesBadInput(t *testing.T) {
	long := `{"groq/ma":["groq/m1","groq/m2","groq/m3","groq/m4","groq/m5","groq/m6"]}`
	cases := []struct{ name, body string }{
		{"not json", `nope`},
		{"not a map of lists", `{"groq/ma":"groq/mb"}`},
		{"unknown provider", `{"groq/ma":["nowhere/mb"]}`},
		{"bare target", `{"groq/ma":["mb"]}`},
		{"a model that falls back to itself", `{"groq/ma":["groq/ma"]}`},
		{"a duplicate in one chain", `{"groq/ma":["groq/mb","groq/mb"]}`},
		{"a chain over the depth limit", long},
		{"an empty source", `{"":["groq/mb"]}`},
		{"a source with whitespace", `{"a b":["groq/mb"]}`},
		{"a body over 64 KiB", `{"groq/ma":["groq/` + strings.Repeat("x", 1<<17) + `"]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, h, _ := fallbackEnv(t, "", &modelUpstream{})
			if rec := sendAs(h, "POST", "/api/fallback", c.body, "machine-tok"); rec.Code != http.StatusBadRequest {
				t.Errorf("code = %d, want 400, body %s", rec.Code, rec.Body.String())
			}
			if len(a.fallbacks(context.Background())) != 0 {
				t.Error("a refused body was stored")
			}
		})
	}
}

func TestFallbackAPIRefusesADashboardKeyToWrite(t *testing.T) {
	a, h, s := fallbackEnv(t, "", &modelUpstream{})
	k, _ := s.CreateAPIKey("laptop", nil)
	if rec := sendAs(h, "POST", "/api/fallback", `{"groq/ma":["groq/mb"]}`, k.Key); rec.Code != http.StatusForbidden {
		t.Errorf("POST with a dashboard key = %d, want 403", rec.Code)
	}
	if len(a.fallbacks(context.Background())) != 0 {
		t.Error("a dashboard key set the fallback")
	}
	if rec := sendAs(h, "GET", "/api/fallback", "", k.Key); rec.Code != 200 {
		t.Errorf("GET with a dashboard key = %d, want 200", rec.Code)
	}
	if rec := sendAs(h, "GET", "/api/fallback", "", "wrong"); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET with a wrong token = %d, want 401", rec.Code)
	}
}

func TestFallbackRoutesAreInTheOpenAPIDoc(t *testing.T) {
	_, h, _ := fallbackEnv(t, "", &modelUpstream{})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackRequest("GET", "/openapi.json", nil))
	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &doc) != nil {
		t.Fatalf("GET /openapi.json = %d", rec.Code)
	}
	for _, m := range []string{"get", "post"} {
		if doc.Paths["/api/fallback"][m] == nil {
			t.Errorf("the document lacks %s /api/fallback", m)
		}
	}
}
