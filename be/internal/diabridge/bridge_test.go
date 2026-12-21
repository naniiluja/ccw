package diabridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeHandler stands in for Dia's handler process: it refuses a request whose
// credential is not the one on file, and answers a Vertex-shaped path with an
// SSE chunk, the way the real one streams an answer back.
type fakeHandler struct {
	gotAuth   chan string
	gotPath   chan string
	gotMethod chan string
	front     string
}

func newFakeHandler(t *testing.T) *fakeHandler {
	t.Helper()
	f := &fakeHandler{
		gotAuth:   make(chan string, 8),
		gotPath:   make(chan string, 8),
		gotMethod: make(chan string, 8),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.gotAuth <- r.Header.Get("Authorization")
		f.gotPath <- r.URL.Path
		f.gotMethod <- r.Method
		if r.Header.Get("Authorization") != "Bearer "+wantToken(r) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"Unauthorized"}`)
			return
		}
		if !strings.Contains(r.URL.Path, "publishers/anthropic/models/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		for _, chunk := range []string{
			"event: message_start\ndata: {\"type\":\"message_start\"}\n\n",
			"event: content_block_delta\ndata: {\"delta\":{\"text\":\"OK\"}}\n\n",
		} {
			fmt.Fprint(w, chunk)
			fl.Flush()
		}
	}))
	t.Cleanup(srv.Close)
	f.front = srv.URL
	return f
}

// wantToken reads the credential the test last wrote, so the fake handler accepts
// the newest turn exactly as the real one does.
func wantToken(r *http.Request) string {
	raw, err := os.ReadFile(portFilePath())
	if err != nil {
		return ""
	}
	var g gateway
	if json.Unmarshal(raw, &g) != nil {
		return ""
	}
	return g.Token
}

// startBridge puts a Bridge on loopback with both faces on real ports and points
// it at a private port file, so no test touches Dia's real gateway file.
//
// Recovery is off: a test that leaves no gateway wants the plain 503 that the
// caller sees when this machine cannot type into Dia, and waiting out the
// recovery timeout would make every such test take twenty seconds.
func startBridge(t *testing.T) *Bridge {
	t.Helper()
	t.Setenv(portFileEnv, filepath.Join(t.TempDir(), "dia-handler.json"))
	b := New()
	b.recover = &recoverer{}
	if err := b.Start("127.0.0.1:0", "127.0.0.1:0"); err != nil {
		t.Fatalf("start bridge: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// writeGateway publishes a port/token pair the way the patched handler does.
func writeGateway(t *testing.T, port int, token string) {
	t.Helper()
	raw, err := json.Marshal(gateway{Port: port, Token: token})
	if err != nil {
		t.Fatalf("marshal gateway: %v", err)
	}
	if err := os.WriteFile(portFilePath(), raw, 0o600); err != nil {
		t.Fatalf("write gateway file: %v", err)
	}
}

// portOf is the port an httptest server is listening on.
func portOf(t *testing.T, rawURL string) int {
	t.Helper()
	_, portStr, err := net.SplitHostPort(strings.TrimPrefix(rawURL, "http://"))
	if err != nil {
		t.Fatalf("split %q: %v", rawURL, err)
	}
	var port int
	if _, err := fmt.Sscanf(portStr, "%d", &port); err != nil {
		t.Fatalf("parse port %q: %v", portStr, err)
	}
	return port
}

// postBack sends one Messages call to the bridge's back face.
func postBack(t *testing.T, b *Bridge, body string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Post("http://"+b.BackAddr()+"/v1/messages", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("post back face: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	raw := readAll(t, resp)
	return resp, raw
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(raw)
}

func TestBridgeReadsTokenFromHandlerFile(t *testing.T) {
	f := newFakeHandler(t)
	b := startBridge(t)
	writeGateway(t, portOf(t, f.front), "sk-test")

	// No Authorization header from ccw: the bridge must supply the credential
	// of the current Dia turn itself, which is the whole point of the back face.
	resp, body := postBack(t, b, `{"model":"claude-opus-4-8","stream":true}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body %s", resp.StatusCode, body)
	}
	if got := <-f.gotAuth; got != "Bearer sk-test" {
		t.Errorf("handler saw Authorization %q, want %q", got, "Bearer sk-test")
	}
	if got := <-f.gotMethod; got != http.MethodPost {
		t.Errorf("handler saw method %q, want POST", got)
	}
	if !strings.Contains(body, "event: content_block_delta") || !strings.Contains(body, "OK") {
		t.Errorf("body did not carry the stream through: %s", body)
	}
}

func TestBridgeCallsTheVertexPathTheHandlerParses(t *testing.T) {
	f := newFakeHandler(t)
	b := startBridge(t)
	writeGateway(t, portOf(t, f.front), "sk-test")

	// Dia's Bedrock upstream only serves streamRawPredict.
	resp, _ := postBack(t, b, `{"model":"claude-opus-4-6"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	got := <-f.gotPath
	want := "/v1/projects/p/locations/l/publishers/anthropic/models/claude-opus-4-6:streamRawPredict"
	if got != want {
		t.Errorf("handler saw path %q, want %q", got, want)
	}
	// Streaming call routes to :streamRawPredict.
	resp2, _ := postBack(t, b, `{"model":"claude-opus-4-6","stream":true}`)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("streaming status = %d", resp2.StatusCode)
	}
	got2 := <-f.gotPath
	want2 := "/v1/projects/p/locations/l/publishers/anthropic/models/claude-opus-4-6:streamRawPredict"
	if got2 != want2 {
		t.Errorf("streaming handler saw path %q, want %q", got2, want2)
	}
}

func TestBridgeRereadsTokenEveryCall(t *testing.T) {
	f := newFakeHandler(t)
	b := startBridge(t)
	writeGateway(t, portOf(t, f.front), "sk-first")

	if resp, body := postBack(t, b, `{"model":"claude-opus-4-8"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("first turn status = %d, body %s", resp.StatusCode, body)
	}
	if got := <-f.gotAuth; got != "Bearer sk-first" {
		t.Fatalf("first turn Authorization = %q", got)
	}

	// Dia regenerates both port and token on every turn, so a cached credential
	// would start failing with 401 after the next chat message in Dia.
	writeGateway(t, portOf(t, f.front), "sk-second")
	if resp, body := postBack(t, b, `{"model":"claude-opus-4-8"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("second turn status = %d, body %s", resp.StatusCode, body)
	}
	if got := <-f.gotAuth; got != "Bearer sk-second" {
		t.Errorf("second turn Authorization = %q, want %q", got, "Bearer sk-second")
	}
}

func TestBridgeFrontFaceKeepsTheCredentialClaudeSends(t *testing.T) {
	f := newFakeHandler(t)
	b := startBridge(t)
	writeGateway(t, portOf(t, f.front), "sk-test")

	req, err := http.NewRequest(http.MethodPost,
		"http://"+b.Addr()+"/v1/projects/p/locations/l/publishers/anthropic/models/claude-opus-4-8:streamRawPredict",
		strings.NewReader(`{"model":"claude-opus-4-8"}`))
	if err != nil {
		t.Fatalf("build front request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer sk-test")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post front face: %v", err)
	}
	defer resp.Body.Close()
	raw := readAll(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body %s", resp.StatusCode, raw)
	}
	if got := <-f.gotAuth; got != "Bearer sk-test" {
		t.Errorf("handler saw Authorization %q, want the one claude sent", got)
	}
	if b.FrontModel() != "claude-opus-4-8" {
		t.Errorf("FrontModel() = %q, want claude-opus-4-8", b.FrontModel())
	}
}

func TestBridgeFrontFaceWithoutAGatewayIsUnavailable(t *testing.T) {
	b := startBridge(t)
	// No gateway file: Dia has not run a chat turn yet.
	req, err := http.NewRequest(http.MethodPost, "http://"+b.Addr()+"/v1/messages", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("build front request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post front face: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
}

func TestBridgeRejectsBadBody(t *testing.T) {
	f := newFakeHandler(t)
	b := startBridge(t)
	writeGateway(t, portOf(t, f.front), "sk-test")

	cases := map[string]string{
		"not json":     `not json at all`,
		"no model":     `{"stream":true}`,
		"empty body":   ``,
		"json null":    `null`,
		"model number": `{"model":42}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			resp, raw := postBack(t, b, body)
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("status = %d, want 400 (body %q)", resp.StatusCode, body)
			}
			if !strings.Contains(raw, "bad request body") {
				t.Errorf("body = %s, want the bad-request message", raw)
			}
			select {
			case got := <-f.gotAuth:
				t.Errorf("handler was called with %q, want no call at all", got)
			default:
			}
		})
	}
}

func TestBridgeRejectsModelWithColon(t *testing.T) {
	f := newFakeHandler(t)
	b := startBridge(t)
	writeGateway(t, portOf(t, f.front), "sk-test")

	resp, raw := postBack(t, b, `{"model":"claude-opus-4-6:streamRawPredict"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
	if !strings.Contains(raw, "model must not contain a colon") {
		t.Errorf("body = %s, want the colon message", raw)
	}
	select {
	case got := <-f.gotPath:
		t.Errorf("handler was called on path %q, want no call at all", got)
	default:
	}
}

func TestBridgeWithoutHandlerFileIsUnavailable(t *testing.T) {
	b := startBridge(t)
	// No gateway file at all: ccw must be told to type 'bridge' in Dia.
	resp, raw := postBack(t, b, `{"model":"claude-opus-4-8"}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
	// The message has to name the action the caller can take, so it is checked
	// through the constant rather than a copy that can drift.
	if !strings.Contains(raw, noHandlerMsg) {
		t.Errorf("body = %s, want the not-ready message", raw)
	}
}

func TestBridgeRejectsAnUnusableGatewayFile(t *testing.T) {
	cases := map[string]string{
		"empty":        ``,
		"not json":     `oops`,
		"zero port":    `{"port":0,"token":"sk-test"}`,
		"empty token":  `{"port":49161,"token":""}`,
		"wrong shape":  `{"port":"49161","token":"sk-test"}`,
		"json array":   `[1,2,3]`,
		"json null":    `null`,
		"missing keys": `{}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			b := startBridge(t)
			if err := os.WriteFile(portFilePath(), []byte(raw), 0o600); err != nil {
				t.Fatalf("write gateway file: %v", err)
			}
			resp, body := postBack(t, b, `{"model":"claude-opus-4-8"}`)
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Errorf("status = %d, want 503", resp.StatusCode)
			}
			if !strings.Contains(body, noHandlerMsg) {
				t.Errorf("body = %s, want the not-ready message", body)
			}
		})
	}
}

func TestBridgeHealthReportsTheLiveGateway(t *testing.T) {
	f := newFakeHandler(t)
	b := startBridge(t)

	resp, err := http.Get("http://" + b.BackAddr() + "/health")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	defer resp.Body.Close()
	var empty struct {
		OK          bool `json:"ok"`
		HandlerPort int  `json:"handlerPort"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&empty); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if empty.OK || empty.HandlerPort != 0 {
		t.Errorf("health before any turn = %+v, want not ok with port 0", empty)
	}

	port := portOf(t, f.front)
	writeGateway(t, port, "sk-test")
	resp2, err := http.Get("http://" + b.BackAddr() + "/health")
	if err != nil {
		t.Fatalf("get health again: %v", err)
	}
	defer resp2.Body.Close()
	var live struct {
		OK          bool `json:"ok"`
		HandlerPort int  `json:"handlerPort"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&live); err != nil {
		t.Fatalf("decode health again: %v", err)
	}
	if !live.OK || live.HandlerPort != port {
		t.Errorf("health after a turn = %+v, want ok with port %d", live, port)
	}
}

func TestBridgeHandsTheStatusTheHandlerChose(t *testing.T) {
	// A handler that refuses the credential answers 401; the bridge must relay
	// that status instead of turning it into its own 503.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":"Unauthorized"}`)
	}))
	defer srv.Close()
	b := startBridge(t)
	writeGateway(t, portOf(t, srv.URL), "sk-stale")

	resp, raw := postBack(t, b, `{"model":"claude-opus-4-8"}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want the handler's 401", resp.StatusCode)
	}
	if !strings.Contains(raw, "Unauthorized") {
		t.Errorf("body = %s, want the handler's own error body", raw)
	}
}

func TestHandlerBadGatewayBecomesUnavailableForFailover(t *testing.T) {
	// When Dia's handler process fails mid-turn (e.g. LLM proxy IPC error:
	// Handler completed), it returns 502 Bad Gateway. ccw does not retry 502,
	// so the bridge translates it to 503 so ccw can retry or failover.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":"LLM proxy IPC error","details":"Error: Handler completed"}`)
	}))
	t.Cleanup(srv.Close)

	b := startBridge(t)
	writeGateway(t, portOf(t, srv.URL), "sk-test")

	resp, raw := postBack(t, b, `{"model":"claude-opus-4-8"}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
	if !strings.Contains(raw, noHandlerMsg) {
		t.Errorf("body = %s, want %q", raw, noHandlerMsg)
	}
}

func TestBridgeSaysTheTurnIsOverWhenTheHandlerIsGone(t *testing.T) {
	// The port is still on file but nothing is listening: Dia's handler built a
	// gateway for one chat turn and exited with it. A stale file must read as
	// "not ready" rather than "upstream is broken", because 503 is the status
	// ccw retries and fails over on, while 502 is neither.
	b := startBridge(t)
	writeGateway(t, 1, "sk-test")

	resp, raw := postBack(t, b, `{"model":"claude-opus-4-8"}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
	if !strings.Contains(raw, noHandlerMsg) {
		t.Errorf("body = %s, want %q", raw, noHandlerMsg)
	}
}

func TestBridgeHealthReportsAGoneGatewayAsNotReady(t *testing.T) {
	// A stale gateway file otherwise makes health look healthy, which is how a
	// dead bridge passes for a working one.
	b := startBridge(t)
	writeGateway(t, 1, "sk-test")

	resp, err := http.Get("http://" + b.BackAddr() + "/health")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	var got struct {
		OK          bool `json:"ok"`
		HandlerPort int  `json:"handlerPort"`
	}
	if err := json.Unmarshal([]byte(readAll(t, resp)), &got); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if got.OK {
		t.Error("ok = true, want false when the gateway on file is gone")
	}
	if got.HandlerPort != 0 {
		t.Errorf("handlerPort = %d, want 0 for a gateway nobody is listening on", got.HandlerPort)
	}
}

func TestBridgeAssemblesThinkingBlocks(t *testing.T) {
	// Dia's own request carries {"thinking":{"type":"adaptive"}}, so the handler
	// streams thinking_delta events. Dropping them loses the reasoning the
	// caller asked for, and returning the text alone is not the same reply.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+wantToken(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for _, chunk := range []string{
			`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-opus-4-8","role":"assistant","usage":{"input_tokens":11}}}`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"weighing it"}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":" then answering"}}`,
			`data: {"type":"content_block_stop","index":0}`,
			`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"OK"}}`,
			`data: {"type":"content_block_stop","index":1}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":22}}`,
			"",
		} {
			fmt.Fprint(w, chunk+"\n")
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(srv.Close)

	b := startBridge(t)
	writeGateway(t, portOf(t, srv.URL), "sk-test")

	resp, raw := postBack(t, b, `{"model":"claude-opus-4-8"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}

	var got struct {
		Content []struct {
			Type     string `json:"type"`
			Thinking string `json:"thinking"`
			Text     string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("decode reply: %v\n%s", err, raw)
	}
	if len(got.Content) != 2 {
		t.Fatalf("content blocks = %d, want 2 (thinking then text): %s", len(got.Content), raw)
	}
	if got.Content[0].Type != "thinking" {
		t.Errorf("first block type = %q, want thinking", got.Content[0].Type)
	}
	if got.Content[0].Thinking != "weighing it then answering" {
		t.Errorf("thinking = %q, want both deltas joined", got.Content[0].Thinking)
	}
	if got.Content[1].Type != "text" || got.Content[1].Text != "OK" {
		t.Errorf("second block = %+v, want text OK", got.Content[1])
	}
	if got.Usage.InputTokens != 11 || got.Usage.OutputTokens != 22 {
		t.Errorf("usage = %+v, want 11 in / 22 out", got.Usage)
	}
}

func TestBridgeStreamsChunkByChunk(t *testing.T) {
	// A reply must reach ccw as the handler produces it, not in one burst at the
	// end, or a chat answer would stall until the whole turn finished.
	sent := make(chan struct{})
	release := make(chan struct{})
	b := startBridge(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"delta\":{\"text\":\"one\"}}\n\n")
		fl.Flush()
		close(sent)
		<-release
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"delta\":{\"text\":\"two\"}}\n\n")
		fl.Flush()
	}))
	defer srv.Close()
	writeGateway(t, portOf(t, srv.URL), "sk-test")

	type result struct {
		first string
		err   error
	}
	results := make(chan result, 1)
	go func() {
		resp, err := http.Post("http://"+b.BackAddr()+"/v1/messages", "application/json",
			strings.NewReader(`{"model":"claude-opus-4-8","stream":true}`))
		if err != nil {
			results <- result{err: err}
			return
		}
		defer resp.Body.Close()
		line := make([]byte, 64)
		n, err := resp.Body.Read(line)
		results <- result{first: string(line[:n]), err: err}
	}()

	<-sent
	close(release)
	got := <-results
	if got.err != nil {
		t.Fatalf("read first chunk: %v", got.err)
	}
	if !strings.Contains(got.first, "one") {
		t.Errorf("first chunk = %q, want it to arrive before the stream ends", got.first)
	}
}

func TestBearerAcceptsBothFormsOfTheToken(t *testing.T) {
	cases := map[string]string{
		"sk-test":        "Bearer sk-test",
		"Bearer sk-test": "Bearer sk-test",
		"bearer sk-test": "Bearer sk-test",
	}
	for token, want := range cases {
		if got := bearer(token); got != want {
			t.Errorf("bearer(%q) = %q, want %q", token, got, want)
		}
	}
}

func TestModelFromPath(t *testing.T) {
	cases := []struct {
		path   string
		want   string
		wantOK bool
	}{
		{"/v1/projects/p/locations/l/publishers/anthropic/models/claude-opus-4-8:streamRawPredict", "claude-opus-4-8", true},
		{"/v1/projects/p/locations/l/publishers/anthropic/models/claude-opus-4-6:rawPredict", "claude-opus-4-6", true},
		{"publishers/anthropic/models/gemini-3-pro", "gemini-3-pro", true},
		{"/v1/messages", "", false},
		{"/v1/projects/p/locations/l/publishers/anthropic/models/", "", false},
		{"/v1/projects/p/locations/l/publishers/anthropic/models/:streamRawPredict", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := modelFromPath(tc.path)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("modelFromPath(%q) = (%q, %t), want (%q, %t)", tc.path, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestStartFailsWithoutLeavingTheFrontHalfRunning(t *testing.T) {
	t.Setenv(portFileEnv, filepath.Join(t.TempDir(), "dia-handler.json"))
	// A listener on the back address makes the second bind fail; the front
	// listener must be released, not left holding the port.
	hold, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("hold back port: %v", err)
	}
	defer hold.Close()
	front := "127.0.0.1:0"
	b := New()
	if err := b.Start(front, hold.Addr().String()); err == nil {
		t.Fatal("Start succeeded, want an error for the taken back address")
	}
	if b.front != nil || b.back != nil {
		t.Error("Start left servers behind after a failed bind")
	}
}

func TestStartRejectsATakenFrontAddress(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer taken.Close()
	b := New()
	if err := b.Start(taken.Addr().String(), "127.0.0.1:0"); err == nil {
		t.Fatal("Start succeeded on a taken front address")
	}
}

func TestCloseIsSafeWithoutStart(t *testing.T) {
	if err := New().Close(); err != nil {
		t.Errorf("Close before Start = %v, want nil", err)
	}
}

func TestBackFaceIgnoresOtherPaths(t *testing.T) {
	b := startBridge(t)
	resp, err := http.Get("http://" + b.BackAddr() + "/v1/chat/completions")
	if err != nil {
		t.Fatalf("get wrong back path: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404 on a path the bridge does not serve", resp.StatusCode)
	}
}

func TestStartDefaultsEmptyAddressesToTheKnownPorts(t *testing.T) {
	t.Setenv(portFileEnv, filepath.Join(t.TempDir(), "dia-handler.json"))
	b := New()
	if err := b.Start(DefaultFrontAddr, DefaultBackAddr); err != nil {
		t.Skipf("default ports are busy on this machine: %v", err)
	}
	defer b.Close()
	if b.Addr() != DefaultFrontAddr || b.BackAddr() != DefaultBackAddr {
		t.Errorf("addresses = %q/%q, want %q/%q", b.Addr(), b.BackAddr(), DefaultFrontAddr, DefaultBackAddr)
	}
}

func TestBridgePassesTheBodyThroughUntouched(t *testing.T) {
	// ccw sends Anthropic Messages JSON; the bridge must not reshape it, and the
	// handler must see the bytes ccw wrote. The body carries its own cache marker,
	// because an unmarked conversation gets one added (cachepoints.go).
	var seen string
	b := startBridge(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "cannot read body", http.StatusBadRequest)
			return
		}
		seen = string(raw)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	writeGateway(t, portOf(t, srv.URL), "sk-test")

	body := `{"anthropic_version":"vertex-2023-10-16","max_tokens":16,"messages":[{"content":[{"cache_control":{"type":"ephemeral"},"text":"hi","type":"text"}],"role":"user"}],"model":"claude-opus-4-8","stream":true}`
	if resp, raw := postBack(t, b, body); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body %s", resp.StatusCode, raw)
	}
	if seen != body {
		t.Errorf("handler saw body %q, want %q", seen, body)
	}
}

// assembled is the non-streaming Anthropic Messages reply assembleSSE builds,
// decoded so a test can read its fields instead of matching raw JSON.
type assembled struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Role       string `json:"role"`
	Model      string `json:"model"`
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Text      string          `json:"text"`
		Thinking  string          `json:"thinking"`
		Signature string          `json:"signature"`
		Data      string          `json:"data"`
		Input     json.RawMessage `json:"input"`
	} `json:"content"`
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// assemble replies with the given SSE lines, so one test can pin one branch of
// the assembler. Every line is written as its own flushed chunk, the way the
// handler produces them.
func assemble(t *testing.T, lines ...string) *assembled {
	t.Helper()
	b := &strings.Builder{}
	for _, line := range lines {
		b.WriteString(line)
		b.WriteString("\n")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		for _, line := range strings.Split(b.String(), "\n") {
			fmt.Fprintln(w, line)
			fl.Flush()
		}
	}))
	t.Cleanup(srv.Close)

	bridge := startBridge(t)
	writeGateway(t, portOf(t, srv.URL), "sk-test")

	resp, raw := postBack(t, bridge, `{"model":"claude-opus-4-8"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var got assembled
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("decode assembled reply: %v (%s)", err, raw)
	}
	return &got
}

func TestAssembleAPingEventChangesNothing(t *testing.T) {
	// Vertex sends ping events to hold the stream open while the model thinks.
	// They carry no content and no stop reason, so a reply that only differs by
	// having had them interleaved must read the same.
	got := assemble(t,
		`data: {"type":"message_start","message":{"id":"msg_p","model":"claude-opus-4-8","role":"assistant","usage":{"input_tokens":3}}}`,
		`data: {"type":"ping"}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"ping"}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}}`,
		`data: {"type":"ping"}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
	)

	if got.ID != "msg_p" || got.Model != "claude-opus-4-8" || got.Role != "assistant" {
		t.Errorf("message = %q/%q/%q, want msg_p/claude-opus-4-8/assistant", got.ID, got.Model, got.Role)
	}
	if len(got.Content) != 1 || got.Content[0].Type != "text" || got.Content[0].Text != "OK" {
		t.Errorf("content = %+v, want one text block OK", got.Content)
	}
	if got.StopReason != "end_turn" {
		t.Errorf("stop_reason = %q, want end_turn", got.StopReason)
	}
	if got.Usage.InputTokens != 3 || got.Usage.OutputTokens != 4 {
		t.Errorf("usage = %+v, want 3 in / 4 out", got.Usage)
	}
}

func TestAssembleAnErrorEventKeepsWhatArrivedAndTheDefaultStopReason(t *testing.T) {
	// An error event carries the upstream's own message in a field the
	// assembler does not read. It must not be mistaken for a stop reason, so a
	// turn that failed mid-answer keeps the blocks it did produce and the
	// default end_turn rather than inventing one.
	got := assemble(t,
		`data: {"type":"message_start","message":{"id":"msg_e","model":"claude-opus-4-8"}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"half an ans"}}`,
		`data: {"type":"error","error":{"type":"overloaded_error","message":"upstream is overloaded"}}`,
	)

	if len(got.Content) != 1 || got.Content[0].Text != "half an ans" {
		t.Errorf("content = %+v, want the text that arrived before the error", got.Content)
	}
	if got.StopReason != "end_turn" {
		t.Errorf("stop_reason = %q, want the default end_turn, not a value read off the error", got.StopReason)
	}
	if got.Usage.OutputTokens != 0 {
		t.Errorf("output_tokens = %d, want 0 when no message_delta arrived", got.Usage.OutputTokens)
	}
}

func TestAssembleAMissingMessageDeltaFallsBackToTheDefaults(t *testing.T) {
	// A turn cut before message_delta carries no stop reason and no output
	// count. The reply still has to be a valid Messages object, so the
	// assembler supplies both itself instead of leaving them absent.
	got := assemble(t,
		`data: {"type":"message_start","message":{"id":"msg_d","model":"claude-opus-4-8"}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"done"}}`,
	)

	if got.Type != "message" || got.Role != "assistant" {
		t.Errorf("type/role = %q/%q, want message/assistant", got.Type, got.Role)
	}
	if got.StopReason != "end_turn" {
		t.Errorf("stop_reason = %q, want the default end_turn", got.StopReason)
	}
	if got.Usage.InputTokens != 0 || got.Usage.OutputTokens != 0 {
		t.Errorf("usage = %+v, want zeros when the stream carried none", got.Usage)
	}
	if len(got.Content) != 1 || got.Content[0].Text != "done" {
		t.Errorf("content = %+v, want the one text block", got.Content)
	}
}

func TestAssembleAStreamCutMidBlockKeepsTheTextItGot(t *testing.T) {
	// The handler's listener dies with its turn, so the stream can end without a
	// content_block_stop. Everything already sent still has to reach the caller:
	// dropping the open block would answer a question with nothing.
	got := assemble(t,
		`data: {"type":"message_start","message":{"id":"msg_c","model":"claude-opus-4-8"}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"the first half"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" and no more"}}`,
	)

	if len(got.Content) != 1 {
		t.Fatalf("content = %+v, want the block that never stopped", got.Content)
	}
	if got.Content[0].Text != "the first half and no more" {
		t.Errorf("text = %q, want both deltas that arrived", got.Content[0].Text)
	}
}

func TestAssembleASignatureCarriesThinkingWithIt(t *testing.T) {
	// A thinking block is signed by the upstream. Dropping the signature leaves
	// the reasoning a caller cannot verify, so it travels with the block.
	got := assemble(t,
		`data: {"type":"message_start","message":{"id":"msg_s","model":"claude-opus-4-8"}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"weighing"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-abc"}}`,
		`data: {"type":"content_block_stop","index":0}`,
	)

	if len(got.Content) != 1 {
		t.Fatalf("content = %+v, want one thinking block", got.Content)
	}
	if got.Content[0].Type != "thinking" || got.Content[0].Thinking != "weighing" {
		t.Errorf("block = %+v, want the thinking that was streamed", got.Content[0])
	}
	if got.Content[0].Signature != "sig-abc" {
		t.Errorf("signature = %q, want sig-abc", got.Content[0].Signature)
	}
}

func TestAssembleARedactedThinkingBlockKeepsItsPlace(t *testing.T) {
	// A redacted block has no readable content, but it holds the index of the
	// reasoning it replaced, so dropping it would shift every later block.
	got := assemble(t,
		`data: {"type":"message_start","message":{"id":"msg_r","model":"claude-opus-4-8"}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"encrypted"}}`,
		`data: {"type":"content_block_stop","index":0}`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"after"}}`,
	)

	if len(got.Content) != 2 {
		t.Fatalf("content = %+v, want the redacted block and the text after it", got.Content)
	}
	if got.Content[0].Type != "redacted_thinking" {
		t.Errorf("first block = %+v, want redacted_thinking", got.Content[0])
	}
	if got.Content[1].Type != "text" || got.Content[1].Text != "after" {
		t.Errorf("second block = %+v, want the text that followed", got.Content[1])
	}
}

func TestAssembleSkipsIndexesTheStreamNeverOpened(t *testing.T) {
	// A delta can arrive for an index whose start was lost. The gap must not
	// become an empty block in the reply, and the block that does have a start
	// must still be assembled.
	got := assemble(t,
		`data: {"type":"message_start","message":{"id":"msg_g","model":"claude-opus-4-8"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"first"}}`,
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"third"}}`,
	)

	if len(got.Content) != 2 {
		t.Fatalf("content = %+v, want the two blocks the stream opened", got.Content)
	}
	if got.Content[0].Text != "first" || got.Content[1].Text != "third" {
		t.Errorf("content = %+v, want first then third, with no gap block", got.Content)
	}
}

func TestAssembleDropsAnEmptyTextBlock(t *testing.T) {
	// Vertex opens a block before it has anything to put in it. An empty text
	// block in the reply would be a block the model never wrote.
	got := assemble(t,
		`data: {"type":"message_start","message":{"id":"msg_t","model":"claude-opus-4-8"}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_stop","index":0}`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"kept"}}`,
	)

	if len(got.Content) != 1 || got.Content[0].Text != "kept" {
		t.Errorf("content = %+v, want only the block that has text", got.Content)
	}
}

func TestAssembleAnUnsupportedStatusRelaysTheBodyUnchanged(t *testing.T) {
	// A refusal from the gateway is already the shape the caller should read, so
	// the bridge relays its status and body rather than assembling an empty
	// message over the top of it.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"type":"rate_limit_error","message":"slow down"}}`)
	}))
	t.Cleanup(srv.Close)
	b := startBridge(t)
	writeGateway(t, portOf(t, srv.URL), "sk-test")

	resp, raw := postBack(t, b, `{"model":"claude-opus-4-8"}`)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("status = %d, want the gateway's 429", resp.StatusCode)
	}
	if raw != `{"error":{"type":"rate_limit_error","message":"slow down"}}` {
		t.Errorf("body = %s, want the gateway's own body byte for byte", raw)
	}
}

func TestAssembleAnErrorStatusWithNoBodyStillCarriesTheStatus(t *testing.T) {
	// A 500 with nothing behind it must still reach the caller as a 500, not as
	// a 200 holding an empty assembled message.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	b := startBridge(t)
	writeGateway(t, portOf(t, srv.URL), "sk-test")

	resp, raw := postBack(t, b, `{"model":"claude-opus-4-8"}`)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("status = %d, want the gateway's 500", resp.StatusCode)
	}
	if raw != "" {
		t.Errorf("body = %q, want it empty as the gateway sent it", raw)
	}
}

// withTimings shortens the handler-hop deadlines of one bridge. It must run
// before the bridge serves a request, because the header deadline lives in the
// handler client, which is rebuilt here.
func withTimings(b *Bridge, header, firstByte, ping time.Duration) {
	b.timing = timings{header, firstByte, ping}
	b.client = newHandlerClient(header)
}

func TestASilentHandlerAnswersUnavailableInBoundedTime(t *testing.T) {
	// The handler takes the connection and never answers. The caller must get
	// the 503 ccw fails over on, quickly, instead of hanging on the turn.
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	// Cleanups run last-in first-out, so the handler is let go before Close
	// waits for it.
	t.Cleanup(func() { close(release) })
	b := startBridge(t)
	withTimings(b, 200*time.Millisecond, time.Minute, time.Minute)
	writeGateway(t, portOf(t, srv.URL), "sk-test")

	for _, body := range []string{`{"model":"claude-opus-4-8"}`, `{"model":"claude-opus-4-8","stream":true}`} {
		start := time.Now()
		resp, raw := postBack(t, b, body)
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Errorf("%s: answered after %v, want the header deadline to cut it", body, elapsed)
		}
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("%s: status = %d, want 503", body, resp.StatusCode)
		}
		if !strings.Contains(raw, noHandlerMsg) {
			t.Errorf("%s: body = %s, want %q", body, raw, noHandlerMsg)
		}
	}
}

func TestACutStreamEndsWithAnAnthropicErrorEvent(t *testing.T) {
	// The handler dies mid-answer. A streaming caller must be told, in the
	// shape Anthropic uses, rather than receive a stream that just stops.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\"}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"par\"}}\n\n")
		w.(http.Flusher).Flush()
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		_ = conn.Close()
	}))
	t.Cleanup(srv.Close)
	b := startBridge(t)
	writeGateway(t, portOf(t, srv.URL), "sk-test")

	resp, raw := postBack(t, b, `{"model":"claude-opus-4-8","stream":true}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body %s", resp.StatusCode, raw)
	}
	if !strings.Contains(raw, "par") {
		t.Errorf("body = %s, want the events sent before the cut", raw)
	}
	i := strings.LastIndex(raw, "event: error\n")
	if i < 0 {
		t.Fatalf("body = %s, want it to end with an error event", raw)
	}
	rest := strings.TrimSpace(raw[i+len("event: error\n"):])
	if !strings.HasPrefix(rest, "data: ") {
		t.Fatalf("error event has no data line: %q", rest)
	}
	var ev struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(rest, "data: ")), &ev); err != nil {
		t.Fatalf("decode error event %q: %v", rest, err)
	}
	if ev.Type != "error" || ev.Error.Type != "overloaded_error" || ev.Error.Message == "" {
		t.Errorf("error event = %+v, want type error, overloaded_error and a message", ev)
	}
}

func TestAQuietHandlerIsKeptAliveWithPings(t *testing.T) {
	// The handler answers headers and then thinks for longer than the ping
	// interval. The caller must see pings while it waits, and none once the
	// real events are flowing.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		fl.Flush()
		time.Sleep(300 * time.Millisecond)
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\"}\n\n")
		fl.Flush()
		time.Sleep(300 * time.Millisecond)
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		fl.Flush()
	}))
	t.Cleanup(srv.Close)
	b := startBridge(t)
	withTimings(b, time.Minute, time.Minute, 40*time.Millisecond)
	writeGateway(t, portOf(t, srv.URL), "sk-test")

	resp, raw := postBack(t, b, `{"model":"claude-opus-4-8","stream":true}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body %s", resp.StatusCode, raw)
	}
	first := strings.Index(raw, "event: message_start")
	if first < 0 {
		t.Fatalf("body = %s, want the real events", raw)
	}
	if !strings.Contains(raw[:first], "event: ping\ndata: {\"type\":\"ping\"}\n\n") {
		t.Errorf("before the first event = %q, want a ping", raw[:first])
	}
	if strings.Contains(raw[first:], "event: ping") {
		t.Errorf("after the first event = %q, want no more pings", raw[first:])
	}
}

func TestAssembleALineLongerThanTheScannerDefault(t *testing.T) {
	// One delta can be far longer than bufio.Scanner's 64 KiB default, such as
	// a large tool input; it must assemble, not fail as a parse error.
	long := strings.Repeat("x", 100<<10)
	got := assemble(t,
		`data: {"type":"message_start","message":{"id":"msg_l","model":"claude-opus-4-8","role":"assistant"}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"`+long+`"}}`,
	)
	if len(got.Content) != 1 || got.Content[0].Text != long {
		t.Errorf("content = %d blocks, want one block holding the 100 KiB text", len(got.Content))
	}
}

// logRecords captures what slog writes while a test runs.
func logRecords(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// prefixLogs returns the diabridge.cache.prefix records written so far.
func prefixLogs(buf *bytes.Buffer) []map[string]any {
	var out []map[string]any
	for _, line := range strings.Split(buf.String(), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == "diabridge.cache.prefix" {
			out = append(out, rec)
		}
	}
	return out
}

// The log says where one request stopped matching the one before it, and never
// carries what the request said.
func TestThePrefixLogSaysWhereTwoRequestsDiverge(t *testing.T) {
	buf := logRecords(t)
	b, _ := serveCompat(t, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	const secret = "SECRET-USER-TEXT"
	req := func(system, msgs string) string {
		return `{"model":"claude-opus-5-5","max_tokens":9,"tools":[{"name":"Bash","input_schema":{},"cache_control":{"type":"ephemeral","ttl":"1h"}}],` +
			`"system":[{"type":"text","text":"` + billingBlock + `"},{"type":"text","text":"` + system + `","cache_control":{"type":"ephemeral"}}],"messages":` + msgs + `}`
	}
	m1 := `[{"role":"user","content":"` + secret + `"},{"role":"assistant","content":"a"}]`
	m2 := `[{"role":"user","content":"` + secret + `"},{"role":"assistant","content":"a"},{"role":"user","content":"b"}]`
	m3 := `[{"role":"user","content":"` + secret + `"},{"role":"assistant","content":"CHANGED"},{"role":"user","content":"b"}]`
	m4 := `[{"role":"user","content":[{"type":"text","text":"` + secret + `"},{"type":"text","text":"late"}]},{"role":"assistant","content":"CHANGED"},{"role":"user","content":"b"}]`
	for _, body := range []string{req("base", m1), req("base", m2), req("base", m3), req("other", m3), req("other", m4)} {
		postBack(t, b, body)
	}
	logs := prefixLogs(buf)
	if len(logs) != 5 {
		t.Fatalf("got %d prefix records, want 5", len(logs))
	}
	// Blocks count tools, then system blocks, then message blocks. The
	// attribution block is gone by then, so Bash is 0, the system block 1 and
	// the messages 2, 3, 4.
	for i, want := range []float64{-1, -1, 3, 1, 3} {
		if got := logs[i]["first_diff"]; got != want {
			t.Errorf("request %d: first_diff = %v, want %v", i, got, want)
		}
	}
	first := logs[0]
	if first["tools_count"] != 1.0 || first["messages"] != 2.0 || first["cache_points"] != 3.0 || first["ttl_1h_points"] != 1.0 {
		t.Errorf("counts = %v", first)
	}
	for _, k := range []string{"tools_sha", "system_sha", "attribution_sha", "thinking_sha"} {
		if _, ok := first[k]; !ok {
			t.Errorf("record has no %s", k)
		}
	}
	if sha, _ := first["attribution_sha"].(string); len(sha) != 12 {
		t.Errorf("attribution_sha = %q, want 12 hex characters", sha)
	}
	if strings.Contains(buf.String(), secret) || strings.Contains(buf.String(), "cch=") {
		t.Error("the log carries request content")
	}
}
