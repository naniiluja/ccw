package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/naniiluja/ccw/internal/store"
	"github.com/naniiluja/ccw/internal/upstream"
)

// accountUpstream answers each account (told apart by its bearer) with the
// status its script names, and records the order the accounts were called in.
type accountUpstream struct {
	mu     sync.Mutex
	calls  []string
	status map[string]int
}

func (u *accountUpstream) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		who := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		u.mu.Lock()
		u.calls = append(u.calls, who)
		code := u.status[who]
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if code != 0 && code != http.StatusOK {
			w.WriteHeader(code)
			fmt.Fprintf(w, `{"error":{"message":"%s answered %d"}}`, who, code)
			return
		}
		fmt.Fprintf(w, `{"ok":"%s"}`, who)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestRetryableStatusIsTheOneListBothCallersUse pins that failover asks the same
// function upstream.Do does. The two lists used to differ: failover retried a 409
// while the retry inside one provider call did not, so a conflict could move ccw to
// another account but was handed straight to the caller when the caller was one
// account only, or the last one standing.
func TestRetryableStatusIsTheOneListBothCallersUse(t *testing.T) {
	cases := []struct {
		name string
		code int
		want bool
	}{
		{"an answer is not busy", http.StatusOK, false},
		{"a malformed request is not busy", http.StatusBadRequest, false},
		{"a refused credential is not busy", http.StatusUnauthorized, false},
		{"an unknown path is not busy", http.StatusNotFound, false},
		{"a conflict is busy", http.StatusConflict, true},
		{"a rate limit is busy", http.StatusTooManyRequests, true},
		{"a server fault is busy", http.StatusInternalServerError, true},
		{"a bad gateway is not busy", http.StatusBadGateway, false},
		{"an unavailable upstream is busy", http.StatusServiceUnavailable, true},
		{"anthropic overloaded is not busy", 529, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := upstream.RetryableStatus(tc.code); got != tc.want {
				t.Errorf("RetryableStatus(%d) = %v, want %v", tc.code, got, tc.want)
			}
		})
	}
}

// TestFailoverAccountMatrix pins the decision the account loop takes for each
// combination of account count, standby, and status: a busy status moves on
// while another account remains, the last account's answer is relayed as it
// came, and a status that is not busy is relayed at once.
func TestFailoverAccountMatrix(t *testing.T) {
	cases := []struct {
		name      string
		accounts  int // 1: only ka; 2: ka normal, kb standby (always tried second)
		status    map[string]int
		wantCode  int
		wantBody  string
		wantCalls string
	}{
		{"one account busy is relayed", 1, map[string]int{"ka": 429}, 429, "ka answered 429", "ka"},
		{"one account ok", 1, nil, 200, `{"ok":"ka"}`, "ka"},
		{"busy first moves to the standby", 2, map[string]int{"ka": 429}, 200, `{"ok":"kb"}`, "ka,kb"},
		{"server error first moves on", 2, map[string]int{"ka": 500}, 200, `{"ok":"kb"}`, "ka,kb"},
		{"conflict first moves on", 2, map[string]int{"ka": 409}, 200, `{"ok":"kb"}`, "ka,kb"},
		{"every account busy relays the last", 2, map[string]int{"ka": 503, "kb": 503}, 503, "kb answered 503", "ka,kb"},
		{"a refusal is not retried", 2, map[string]int{"ka": 400}, 400, "ka answered 400", "ka"},
		{"a plain 401 is not retried", 2, map[string]int{"ka": 401}, 401, "ka answered 401", "ka"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := &accountUpstream{status: tc.status}
			url := u.start(t)
			s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
			defer s.Close()
			s.CreateConnection("groq", "a", "ka")
			if tc.accounts == 2 {
				b, _ := s.CreateConnection("groq", "b", "kb")
				if err := s.SetStandby(b.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			h := New(s, map[string]string{"groq": url})
			rec := postV1(h, `{"model":"groq/llama","messages":[]}`)
			if rec.Code != tc.wantCode || !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Errorf("code=%d body=%s, want %d with %q", rec.Code, rec.Body.String(), tc.wantCode, tc.wantBody)
			}
			u.mu.Lock()
			got := strings.Join(u.calls, ",")
			u.mu.Unlock()
			if got != tc.wantCalls {
				t.Errorf("calls = %s, want %s", got, tc.wantCalls)
			}
		})
	}
}

// An OAuth account that keeps answering 401 is refreshed exactly once, sent
// exactly twice, and the caller sees the provider's second 401.
func TestFailoverRefreshesOAuthOnceOn401(t *testing.T) {
	var refreshes, sends int32
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&refreshes, 1)
		fmt.Fprintf(w, `{"access_token":"tok-%d","expires_in":3600}`, n)
	}))
	defer tokenSrv.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&sends, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"still revoked"}}`))
	}))
	defer up.Close()

	s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	defer s.Close()
	c, _ := s.CreateConnection("claude", "P", "revoked-token")
	s.SetOAuth(c.ID, store.OAuthCreds{
		RefreshToken: "rt", TokenURL: tokenSrv.URL, ClientID: "cid",
		ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
	h := NewWithAuth(s, map[string]string{"claude": up.URL}, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackRequest("POST", "/v1/messages", strings.NewReader(`{"model":"claude/m","max_tokens":1}`)))

	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "still revoked") {
		t.Errorf("code=%d body=%s, want the upstream 401 relayed", rec.Code, rec.Body.String())
	}
	if n := atomic.LoadInt32(&refreshes); n != 1 {
		t.Errorf("refreshes = %d, want exactly 1", n)
	}
	if n := atomic.LoadInt32(&sends); n != 2 {
		t.Errorf("upstream sends = %d, want 2 (first try and one retry)", n)
	}
}

// A Copilot bearer the upstream refuses is exchanged again and the call is
// sent once more with the new one.
func TestFailoverReexchangesCopilotOn401(t *testing.T) {
	var exchanges int32
	ex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&exchanges, 1)
		fmt.Fprintf(w, `{"token":"cop-%d","expires_at":%d}`, n, time.Now().Add(time.Hour).Unix())
	}))
	defer ex.Close()
	old := copilotTokenURL
	copilotTokenURL = ex.URL
	defer func() { copilotTokenURL = old }()

	var mu sync.Mutex
	var auths []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer cop-2" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":{"message":"bad bearer"}}`))
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer up.Close()
	s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	defer s.Close()
	s.CreateConnection("github", "gh", "gho_abc")
	h := New(s, map[string]string{"github": up.URL})

	rec := postV1(h, `{"model":"github/gpt-4.1","messages":[]}`)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"ok":true}` {
		t.Errorf("code=%d body=%s, want the retried answer", rec.Code, rec.Body.String())
	}
	mu.Lock()
	got := strings.Join(auths, ",")
	mu.Unlock()
	if got != "Bearer cop-1,Bearer cop-2" {
		t.Errorf("upstream auths = %s, want cop-1 then cop-2", got)
	}
	if n := atomic.LoadInt32(&exchanges); n != 2 {
		t.Errorf("exchanges = %d, want 2", n)
	}
}

// Copilot's 400 that names /responses sends the call there (the request is
// prepared a second time); any other 400 reaches the caller unchanged.
func TestFailoverCopilotResponsesRetry(t *testing.T) {
	cases := []struct {
		name      string
		model     string
		refusal   string
		wantPaths string
		wantCode  int
		wantBody  string
	}{
		{"responses only is retried there", "gpt-4.1-chartest-a",
			`{"error":{"message":"model is not accessible via the /chat/completions endpoint"}}`,
			"/chat/completions,/responses", 200, `"content":"from responses"`},
		{"another refusal is relayed", "gpt-4.1-chartest-b",
			`{"error":{"message":"max_tokens is too large"}}`,
			"/chat/completions", 400, "max_tokens is too large"},
	}
	ex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"token":"cop","expires_at":%d}`, time.Now().Add(time.Hour).Unix())
	}))
	defer ex.Close()
	old := copilotTokenURL
	copilotTokenURL = ex.URL
	defer func() { copilotTokenURL = old }()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			copilotResponsesModels.Delete(tc.model)
			t.Cleanup(func() { copilotResponsesModels.Delete(tc.model) })
			var mu sync.Mutex
			var paths []string
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				switch r.URL.Path {
				case "/chat/completions":
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					io.WriteString(w, tc.refusal)
				case "/responses":
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"from responses\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n")
				}
			}))
			defer up.Close()
			s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
			defer s.Close()
			s.CreateConnection("github", "gh", "gho")
			h := New(s, map[string]string{"github": up.URL})

			rec := postV1(h, `{"model":"github/`+tc.model+`","messages":[{"role":"user","content":"hi"}]}`)
			if rec.Code != tc.wantCode || !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Errorf("code=%d body=%s, want %d with %q", rec.Code, rec.Body.String(), tc.wantCode, tc.wantBody)
			}
			mu.Lock()
			got := strings.Join(paths, ",")
			mu.Unlock()
			if got != tc.wantPaths {
				t.Errorf("paths = %s, want %s", got, tc.wantPaths)
			}
		})
	}
}

// An Antigravity account whose project cannot be found is skipped (an
// errSkipAccount, not a refusal of the request): the next account answers, and
// with no other account the caller hears that none was usable.
func TestFailoverSkipsAnAccountWithoutAProject(t *testing.T) {
	cases := []struct {
		name     string
		withB    bool
		wantCode int
		wantBody string
	}{
		{"the next account answers", true, 200, `"content":"OK"`},
		{"no account left", false, 500, "no usable account"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var bodies []string
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				switch {
				case strings.HasSuffix(r.URL.Path, ":loadCodeAssist"):
					w.WriteHeader(http.StatusForbidden)
				case strings.HasSuffix(r.URL.Path, ":fetchAvailableModels"):
					w.Write([]byte(`{"models":{"gemini-3-flash":{}}}`))
				default:
					mu.Lock()
					bodies = append(bodies, string(b))
					mu.Unlock()
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, `data: {"response":{"responseId":"r","modelVersion":"gemini-3-flash","candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"STOP"}]}}`+"\n\n")
				}
			}))
			defer up.Close()
			old := antigravityProdURL
			antigravityProdURL = up.URL
			defer func() { antigravityProdURL = old }()

			s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
			defer s.Close()
			s.CreateConnection("antigravity", "a", "fake-access-a")
			if tc.withB {
				b, _ := s.CreateConnection("antigravity", "b", "fake-access-b")
				s.SetMeta(b.ID, map[string]string{"projectId": "proj-b"})
				s.SetStandby(b.ID, true)
			}
			h := New(s, map[string]string{"antigravity": up.URL})
			rec := postV1(h, `{"model":"antigravity/gemini-3-flash","messages":[{"role":"user","content":"hi"}]}`)
			if rec.Code != tc.wantCode || !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Errorf("code=%d body=%s, want %d with %q", rec.Code, rec.Body.String(), tc.wantCode, tc.wantBody)
			}
			mu.Lock()
			defer mu.Unlock()
			if tc.withB && (len(bodies) != 1 || !strings.Contains(bodies[0], `"project":"proj-b"`)) {
				t.Errorf("generation calls = %q, want one, on proj-b", bodies)
			}
			if !tc.withB && len(bodies) != 0 {
				t.Errorf("generation calls = %q, want none", bodies)
			}
		})
	}
}

// A stream the provider breaks after its first event still reaches the caller
// up to the break, in both the passed-through and the translated shape, and
// the handler returns rather than waiting on the pipe.
func TestFailoverStreamCutMidway(t *testing.T) {
	cases := []struct {
		name string
		path string
		body string
	}{
		{"same shape", "/v1/chat/completions", `{"model":"groq/llama","stream":true,"messages":[]}`},
		{"translated", "/v1/messages", `{"model":"groq/llama","stream":true,"max_tokens":5,"messages":[{"role":"user","content":"hi"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, `data: {"id":"c1","object":"chat.completion.chunk","model":"llama","choices":[{"index":0,"delta":{"role":"assistant","content":"Hel"},"finish_reason":null}]}`+"\n\n")
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			}))
			defer up.Close()
			s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
			defer s.Close()
			s.CreateConnection("groq", "a", "ka")
			h := New(s, map[string]string{"groq": up.URL})

			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, loopbackRequest("POST", tc.path, strings.NewReader(tc.body)))
				done <- rec
			}()
			rec := waitFor(t, done, "the cut stream to be relayed")
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Hel") {
				t.Errorf("code=%d body=%s, want 200 with the first event", rec.Code, rec.Body.String())
			}
		})
	}
}

// overloadUpstream answers each account (told apart by its bearer) with the status
// its script names, and the Retry-After and x-should-retry headers it is told to.
type overloadUpstream struct {
	mu          sync.Mutex
	calls       map[string]int
	status      map[string]int
	retryAfter  string
	shouldRetry string
}

func (u *overloadUpstream) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		who := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		u.mu.Lock()
		u.calls[who]++
		code := u.status[who]
		ra, sr := u.retryAfter, u.shouldRetry
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if code != 0 && code != http.StatusOK {
			if ra != "" {
				w.Header().Set("Retry-After", ra)
			}
			if sr != "" {
				w.Header().Set("X-Should-Retry", sr)
			}
			w.WriteHeader(code)
			fmt.Fprintf(w, `{"error":{"message":"%s answered %d"}}`, who, code)
			return
		}
		fmt.Fprintf(w, `{"ok":"%s"}`, who)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (u *overloadUpstream) hits(who string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.calls[who]
}

func (u *overloadUpstream) set(who string, code int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.status[who] = code
}

// An account that keeps answering 5xx or 529 is parked once it reaches the
// threshold, so the next request goes to the other account without the round trip.
func TestFailoverParksAnOverloadedAccount(t *testing.T) {
	for _, code := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable, 529} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			u := &overloadUpstream{calls: map[string]int{}, status: map[string]int{"ka": code}}
			url := u.start(t)
			s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
			defer s.Close()
			a1, _ := s.CreateConnection("groq", "a", "ka")
			b, _ := s.CreateConnection("groq", "b", "kb")
			if err := s.SetStandby(b.ID, true); err != nil {
				t.Fatal(err)
			}
			a, h := newServer(s, map[string]string{"groq": url}, nil)
			for i := 0; i < overloadThreshold; i++ {
				postV1(h, `{"model":"groq/llama","messages":[]}`)
			}
			if got := u.hits("ka"); got != overloadThreshold {
				t.Fatalf("ka called %d times before the park, want %d", got, overloadThreshold)
			}
			if a.parks.overloadedUntil(a1.ID, "llama").IsZero() {
				t.Fatal("the account was not parked at the threshold")
			}
			rec := postV1(h, `{"model":"groq/llama","messages":[]}`)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "kb") {
				t.Errorf("code=%d body=%s, want 200 from kb", rec.Code, rec.Body.String())
			}
			if got := u.hits("ka"); got != overloadThreshold {
				t.Errorf("the parked account was called again: %d calls", got)
			}
		})
	}
}

// One account alone is parked too, and while it is the caller is answered at
// once with a Retry-After of at most 60 whole seconds and the upstream's own
// x-should-retry, with no call upstream.
func TestFailoverParksASingleOverloadedAccount(t *testing.T) {
	u := &overloadUpstream{calls: map[string]int{}, status: map[string]int{"ka": 503}, retryAfter: "120", shouldRetry: "true"}
	url := u.start(t)
	s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	defer s.Close()
	s.CreateConnection("groq", "a", "ka")
	h := New(s, map[string]string{"groq": url})
	var rec *httptest.ResponseRecorder
	for i := 0; i < overloadThreshold; i++ {
		rec = postV1(h, `{"model":"groq/llama","messages":[]}`)
	}
	if got := rec.Header().Get("Retry-After"); got != "60" {
		t.Errorf("the answer that parked the account says Retry-After %q, want 60", got)
	}
	for _, path := range []string{"/v1/chat/completions", "/v1/messages"} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, loopbackRequest("POST", path, strings.NewReader(`{"model":"groq/llama","max_tokens":5,"messages":[{"role":"user","content":"hi"}]}`)))
			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("code = %d, want 503 while parked", rec.Code)
			}
			ra, err := strconv.Atoi(rec.Header().Get("Retry-After"))
			if err != nil || ra < 1 || ra > 60 {
				t.Errorf("Retry-After = %q, want whole seconds in 1..60", rec.Header().Get("Retry-After"))
			}
			if got := rec.Header().Get("X-Should-Retry"); got != "true" {
				t.Errorf("x-should-retry = %q, want the upstream's true", got)
			}
		})
	}
	if got := u.hits("ka"); got != overloadThreshold {
		t.Errorf("the parked account was called %d times, want %d", got, overloadThreshold)
	}
}

// A park runs out and the account is tried again; its success wipes the count, so
// one more failure does not park it straight away.
func TestFailoverOverloadParkExpiresAndASuccessClearsTheCount(t *testing.T) {
	u := &overloadUpstream{calls: map[string]int{}, status: map[string]int{"ka": 503}}
	url := u.start(t)
	s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	defer s.Close()
	c, _ := s.CreateConnection("groq", "a", "ka")
	a, h := newServer(s, map[string]string{"groq": url}, nil)
	for i := 0; i < overloadThreshold; i++ {
		postV1(h, `{"model":"groq/llama","messages":[]}`)
	}
	if a.parks.overloadedUntil(c.ID, "llama").IsZero() {
		t.Fatal("precondition: parked")
	}
	a.parks.overload(c.ID, "llama", time.Now().Add(30*time.Millisecond), "")
	time.Sleep(50 * time.Millisecond)
	// One short of the threshold again, then a success in between.
	for i := 0; i < overloadThreshold-1; i++ {
		postV1(h, `{"model":"groq/llama","messages":[]}`)
	}
	if got := u.hits("ka"); got != 2*overloadThreshold-1 {
		t.Fatalf("ka called %d times, want it tried again once the park ran out", got)
	}
	u.set("ka", http.StatusOK)
	if rec := postV1(h, `{"model":"groq/llama","messages":[]}`); rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	u.set("ka", http.StatusServiceUnavailable)
	postV1(h, `{"model":"groq/llama","messages":[]}`)
	if !a.parks.overloadedUntil(c.ID, "llama").IsZero() {
		t.Error("one failure after a success parked the account: the success did not clear the count")
	}
}

// A stream that breaks after bytes reached the caller is not a strike against the
// next account: the fallback was never called, and nothing is held against it.
func TestFailoverMidStreamFailureIsNotHeldAgainstTheFallback(t *testing.T) {
	var kbHits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if strings.HasSuffix(r.Header.Get("Authorization"), "kb") {
			kbHits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"id":"c1","object":"chat.completion.chunk","model":"llama","choices":[{"index":0,"delta":{"role":"assistant","content":"Hel"},"finish_reason":null}]}`+"\n\n")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	defer up.Close()
	s, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	defer s.Close()
	s.CreateConnection("groq", "a", "ka")
	b, _ := s.CreateConnection("groq", "b", "kb")
	if err := s.SetStandby(b.ID, true); err != nil {
		t.Fatal(err)
	}
	a, h := newServer(s, map[string]string{"groq": up.URL}, nil)
	for i := 0; i < overloadThreshold; i++ {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, loopbackRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"groq/llama","stream":true,"messages":[]}`)))
			done <- rec
		}()
		if rec := waitFor(t, done, "the cut stream"); !strings.Contains(rec.Body.String(), "Hel") {
			t.Fatalf("body = %s, want the first event", rec.Body.String())
		}
	}
	if n := kbHits.Load(); n != 0 {
		t.Errorf("the fallback was called %d times after bytes reached the caller", n)
	}
	if a.parks.strikeCount(b.ID, "llama") != 0 || !a.parks.overloadedUntil(b.ID, "llama").IsZero() {
		t.Error("the mid-stream failure was recorded against the fallback account")
	}
}
