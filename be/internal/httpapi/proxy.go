package httpapi

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/naniiluja/ccw/internal/drift"
	"github.com/naniiluja/ccw/internal/filter"
	"github.com/naniiluja/ccw/internal/provider"
	"github.com/naniiluja/ccw/internal/store"
	"github.com/naniiluja/ccw/internal/translate"
	"github.com/naniiluja/ccw/internal/usage"
)

// The tap keeps a bounded copy of one response to read the token counts. A
// stream carries its usage at the tail (OpenAI's final chunk, Anthropic's
// message_delta) while Anthropic's input count sits near the head, so the tap
// keeps both ends and drops the middle. This bounds memory on a large stream.
var (
	usageTapHeadLimit = 1 << 20
	usageTapTailLimit = 256 << 10
)

// hopByHop headers belong to a single transport hop and must not be forwarded.
var hopByHop = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

// newOutbound builds the upstream request for one connection: the target URL,
// the caller's headers minus this hop's, the provider identity and defaults, and
// the stored credential. Accept-Encoding is forced to identity so the usage tap
// always reads plain bytes.
func (a *api) newOutbound(r *http.Request, p provider.Provider, providerID, path, secret string, body io.Reader) (*http.Request, error) {
	base := p.BaseURL
	if over, ok := a.baseOverride[providerID]; ok {
		base = over
	}
	target := base + "/" + path
	// The caller's query belongs to the caller's endpoint. It goes upstream only
	// when the call stays on that endpoint: on a translated one it would land on
	// the provider's own query (Claude Code's ?beta=true after ?alt=sse).
	if r.URL.RawQuery != "" && path == r.PathValue("path") {
		target += "?" + r.URL.RawQuery
	}
	out, err := http.NewRequestWithContext(r.Context(), r.Method, target, body)
	if err != nil {
		return nil, err
	}
	for k, vs := range r.Header {
		// Authorization and X-Api-Key carry ccw's own token, which must never
		// reach a provider; the account's credential replaces them below. A clean
		// provider gets none of the caller's headers.
		if p.Clean || hopByHop[k] || k == "Authorization" || k == "X-Api-Key" || k == "Host" || k == "Accept-Encoding" {
			continue
		}
		for _, v := range vs {
			out.Header.Add(k, v)
		}
	}
	out.Header.Set("Accept-Encoding", "identity")
	for k, v := range p.Defaults {
		if out.Header.Get(k) == "" {
			out.Header.Set(k, v)
		}
	}
	for k, v := range p.Identity {
		out.Header.Set(k, v)
	}
	if p.RequestIDHeader != "" {
		out.Header.Set(p.RequestIDHeader, newRequestID())
	}
	if p.AccountHeader != "" {
		if id := chatgptAccountID(secret); id != "" {
			out.Header.Set(p.AccountHeader, id)
		}
	}
	if s := zenSessionOf(r); s != nil && s.id != "" {
		for _, h := range p.SessionHeaders {
			out.Header.Set(h, s.id)
		}
	}
	if p.SessionHeader != "" && out.Header.Get(p.SessionHeader) == "" {
		out.Header.Set(p.SessionHeader, sessionFor(providerID, secret))
	}
	// Header filters run after the defaults and the identity, so they can drop
	// one of those too; the credential itself is never dropped.
	for _, h := range filter.Headers(a.rulesFor(providerID)) {
		if h != http.CanonicalHeaderKey(p.AuthHeader) {
			out.Header.Del(h)
		}
	}
	if p.AuthHeader != "" {
		out.Header.Set(p.AuthHeader, p.AuthPrefix+secret)
	}
	return out, nil
}

// relayObserved relays a passthrough answer and shows it to the drift observer.
func (a *api) relayObserved(w http.ResponseWriter, resp *http.Response, connID, provider, path string) {
	a.rate.capture(connID, resp.Header)
	for k, vs := range resp.Header {
		if hopByHop[k] {
			continue
		}
		copyHeader(w.Header(), k, vs)
	}
	w.WriteHeader(resp.StatusCode)
	lg := a.respLog(resp)
	tapped := streamBody(lg, w, resp)
	a.recordUsage(lg, connID, keyIDOf(resp), tapped, resp.Header.Get("Content-Encoding"))
	if resp.StatusCode < 300 && resp.Header.Get("Content-Encoding") == "" && watched(provider) {
		a.drift.Observe(drift.Response, provider, path, tapped, isEventStream(resp, tapped))
	}
}

// isEventStream tells a stream from a whole body, by header or by content
// (Codex labels its stream application/json).
func isEventStream(resp *http.Response, body []byte) bool {
	if strings.Contains(resp.Header.Get("Content-Type"), "event-stream") {
		return true
	}
	return bytes.HasPrefix(body, []byte("event:")) || bytes.HasPrefix(body, []byte("data:"))
}

// recordUsage reads the token counts out of a response the proxy already sent
// and folds them into the daily counter. It never changes what the caller
// received, and a body with no usage adds no row.
//
// A client that sends Accept-Encoding: gzip gets a gzip body that Go does not
// auto-decompress, so the tap holds compressed bytes. The counter decompresses
// its own copy; the caller still gets the original bytes untouched.
func (a *api) recordUsage(lg *slog.Logger, connID, keyID string, body []byte, contentEncoding string) {
	if contentEncoding == "gzip" {
		if plain, err := gunzip(body); err == nil {
			body = plain
		} else {
			return
		}
	}
	c := usage.Parse(body)
	if !c.Found {
		return
	}
	day := usageDay(time.Now())
	// A failure must not affect the request the caller already has; the counter
	// is a convenience, not part of the proxy contract. Log it so a store fault
	// (a lock, a full disk) is visible instead of losing counts in silence.
	if err := a.store.AddUsage(day, connID, c.Model, c.InputTokens, c.OutputTokens); err != nil {
		lg.Error("usage.record.fail", "connection", connID, "err", err)
	}
	if keyID != "" {
		if err := a.store.AddKeyUsage(day, keyID, c.Model, c.InputTokens, c.OutputTokens); err != nil {
			lg.Error("usage.record.fail", "api_key_id", keyID, "err", err)
		}
	}
}

// gunzip decompresses a gzip body, bounded so a hostile stream cannot exhaust
// memory through the tap.
func gunzip(b []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(io.LimitReader(zr, int64(usageTapHeadLimit+usageTapTailLimit)))
}

// streamBody copies the upstream body to the caller and flushes each chunk as it
// arrives. A plain io.Copy would let the server buffer, which holds a streamed
// response until the upstream finishes and breaks every SSE client.
//
// It returns a bounded copy of the body so the usage counter can be read without
// a second upstream call. The tap only reads; the caller's bytes are written
// first and are never altered by it.
func streamBody(lg *slog.Logger, w http.ResponseWriter, resp *http.Response) []byte {
	rc := http.NewResponseController(w)
	tap := &respTap{headLimit: usageTapHeadLimit, tailLimit: usageTapTailLimit}
	buf := make([]byte, 32*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return tap.bytes()
			}
			tap.write(buf[:n])
			// A flush failure only means this writer cannot flush; keep copying.
			_ = rc.Flush()
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				// A stream cut in the middle still reaches the caller as a 200
				// with a short body, so only this line says why it stopped.
				lg.Warn("proxy.stream.cut", "err", readErr)
				tellAnthropicCaller(w, resp)
			}
			return tap.bytes()
		}
	}
}

// tellAnthropicCaller ends a cut SSE stream with an Anthropic error event, so
// the caller's SDK reports a failure instead of taking a short stream for a
// finished one. Other callers and non-SSE bodies are left as they are.
func tellAnthropicCaller(w http.ResponseWriter, resp *http.Response) {
	aw, ok := findAPIWriter(w)
	if !ok || aw.shape != translate.Anthropic || !strings.Contains(resp.Header.Get("Content-Type"), "event-stream") {
		return
	}
	io.WriteString(w, "event: error\ndata: "+`{"type":"error","error":{"type":"api_error","message":"upstream stream was cut before it finished"}}`+"\n\n")
	_ = http.NewResponseController(w).Flush()
}

// respTap keeps the head and the tail of a response and drops the middle. Usage
// lives at one end or the other, so both ends together carry it while memory
// stays bounded to headLimit + tailLimit.
type respTap struct {
	head      bytes.Buffer
	tail      []byte
	headLimit int
	tailLimit int
	total     int
}

func (t *respTap) write(p []byte) {
	t.total += len(p)
	if room := t.headLimit - t.head.Len(); room > 0 {
		if room >= len(p) {
			t.head.Write(p)
		} else {
			t.head.Write(p[:room])
		}
	}
	t.tail = append(t.tail, p...)
	if len(t.tail) > t.tailLimit {
		t.tail = t.tail[len(t.tail)-t.tailLimit:]
	}
}

// bytes returns the captured body. When the response fit inside the head, that
// is the whole body. Otherwise it joins head and tail with a newline; a line
// split across the gap fails to parse and is skipped, which is harmless because
// usage is a whole line at one end.
func (t *respTap) bytes() []byte {
	if t.total <= t.headLimit {
		return t.head.Bytes()
	}
	out := make([]byte, 0, t.head.Len()+1+len(t.tail))
	out = append(out, t.head.Bytes()...)
	out = append(out, '\n')
	out = append(out, t.tail...)
	return out
}

func (a *api) connection(id string) (store.Connection, error) {
	list, err := a.store.ListConnections()
	if err != nil {
		return store.Connection{}, err
	}
	for _, c := range list {
		if c.ID == id {
			return c, nil
		}
	}
	return store.Connection{}, errors.New("not found")
}

// newRequestID returns a random UUIDv4 for a per-request id header.
func newRequestID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// chatgptAccountID reads the ChatGPT account id from an OpenAI access token,
// a JWT whose "https://api.openai.com/auth" claim carries it.
func chatgptAccountID(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Auth struct {
			AccountID string `json:"chatgpt_account_id"`
		} `json:"https://api.openai.com/auth"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	return claims.Auth.AccountID
}

// sessionFor is a stable session id per provider and credential, so the
// upstream can keep its prompt cache across a conversation's calls.
func sessionFor(providerID, secret string) string {
	h := sha256.Sum256([]byte(providerID + "\x00" + secret))
	b := h[:16]
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// respLog returns the logger of the call an answer belongs to, or the
// server's logger for an answer with no request.
func (a *api) respLog(resp *http.Response) *slog.Logger {
	if resp == nil || resp.Request == nil {
		return a.logger()
	}
	return a.logFor(resp.Request.Context())
}

// keyIDOf names the API key behind a response: the outbound request carries
// the caller's context, and with it the caller.
func keyIDOf(resp *http.Response) string {
	if resp == nil || resp.Request == nil {
		return ""
	}
	return principalOf(resp.Request).keyID
}

// copyHeader relays one upstream header. A request id replaces ccw's own
// instead of adding a second value.
func copyHeader(h http.Header, k string, vs []string) {
	if slices.Contains(requestIDHeaders, k) {
		h[k] = append([]string(nil), vs...)
		return
	}
	for _, v := range vs {
		h.Add(k, v)
	}
}

// A request reaches a provider in the provider's own shape. When the caller
// speaks the same shape, the bytes pass through untouched both ways; that is
// the point of ccw. The one edit is the model id, which ccw stripped of
// its provider prefix on the way in and puts back on the way out (replyEditor). Only when the shapes differ is the request translated,
// with OpenAI Chat Completions as the hub: caller → chat → provider on the way
// in, provider → chat chunks → caller on the way out.

// clientShape names the shape of a caller's request from its path, or "" for a
// path ccw forwards untouched (embeddings, …).
func clientShape(path string) string {
	switch strings.Trim(path, "/") {
	case "chat/completions":
		return translate.OpenAI
	case "messages":
		return translate.Anthropic
	}
	return ""
}

// shapeOf names the request shape a provider speaks by default.
func shapeOf(p provider.Provider) string {
	if p.API == "" {
		return translate.OpenAI
	}
	return p.API
}

// copilotResponsesModels are the Copilot models learned to answer only on
// /responses: Copilot says so with a 400, and the call is retried there.
var copilotResponsesModels sync.Map

var copilotClaude = regexp.MustCompile(`(?i)claude`)

// shapeFor names the shape and endpoint path a provider takes for one model.
func shapeFor(p provider.Provider, model string) (shape, path string) {
	// Dia speaks Messages, but not to a network provider: the bridge rebuilds
	// the Vertex-shaped path its handler expects, so ccw only has to name the
	// bridge's own endpoint.
	if p.ID == "dia" {
		return translate.Anthropic, "v1/messages"
	}
	if p.Exchange == "copilot" {
		if copilotClaude.MatchString(model) {
			return translate.Anthropic, "v1/messages"
		}
		if _, ok := copilotResponsesModels.Load(model); ok {
			return translate.Responses, "responses"
		}
	}
	switch s := shapeOf(p); s {
	case translate.Antigravity:
		return s, "v1internal:streamGenerateContent?alt=sse"
	case translate.Anthropic:
		return s, "messages"
	case translate.Responses:
		return s, "responses"
	case translate.OpenAI:
		return s, "chat/completions"
	default:
		return s, ""
	}
}

// translatable reports whether ccw can reach a provider shape from a caller.
func translatable(shape string) bool {
	switch shape {
	case translate.OpenAI, translate.Anthropic, translate.Responses, translate.Antigravity:
		return true
	}
	return false
}

// toProvider converts a caller's request to the provider's shape.
func toProvider(body []byte, client, want string) ([]byte, error) {
	hub := body
	var err error
	switch client {
	case translate.Anthropic:
		hub, err = translate.AnthropicToOpenAI(body)
	}
	if err != nil {
		return nil, err
	}
	switch want {
	case translate.Anthropic:
		return translate.OpenAIToAnthropic(hub)
	case translate.Responses:
		return translate.OpenAIToResponses(hub)
	}
	return hub, nil
}

// alwaysStreams reports whether a provider shape is only ever called streaming.
func alwaysStreams(shape string) bool {
	switch shape {
	case translate.Responses, translate.Antigravity, translate.Zen, translate.ZenResponses:
		return true
	}
	return false
}

// maxTranslatedBody bounds a whole (non-streamed) response read for translation.
const maxTranslatedBody = 32 << 20

// relayVia answers the caller in its own shape (to) from a response in the
// provider's shape (via). stream is what the caller asked for; reply says what
// a Messages caller's answer must carry.
func (a *api) relayVia(w http.ResponseWriter, resp *http.Response, connID, to, via string, stream bool, reply translate.Reply, provider, path string) {
	a.rate.capture(connID, resp.Header)
	for k, vs := range resp.Header {
		if hopByHop[k] || k == "Content-Length" || k == "Content-Type" || k == "Content-Encoding" {
			continue
		}
		copyHeader(w.Header(), k, vs)
	}
	// Codex (the provider) streams its events under a Content-Type of application/json, so a
	// shape that only ever streams is read as a stream whatever the header says.
	isSSE := strings.Contains(resp.Header.Get("Content-Type"), "event-stream") || alwaysStreams(via)
	if resp.StatusCode >= 400 || !isSSE {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxTranslatedBody))
		if err != nil {
			writeError(w, http.StatusBadGateway, "cannot read the upstream answer")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// An error body under 200 is still an error: the caller's SDK would
		// otherwise read it as an answer.
		status := resp.StatusCode
		if status < 400 && isErrorBody(body) {
			status = http.StatusBadGateway
		}
		if via == translate.Zen || via == translate.ZenResponses {
			status, body = translate.ZenStatus(status, body)
		}
		if status >= 400 {
			w.WriteHeader(status)
			w.Write(translate.Error(status, body, to))
			return
		}
		out, err := wholeToClient(body, via, to, reply)
		if err != nil {
			writeError(w, http.StatusBadGateway, "cannot translate the upstream answer")
			return
		}
		w.WriteHeader(resp.StatusCode)
		w.Write(out)
		a.recordUsage(a.respLog(resp), connID, keyIDOf(resp), body, "")
		if watched(provider) {
			a.drift.Observe(drift.Response, provider, path, body, false)
		}
		return
	}

	// Stream: provider events → chat chunks (in a goroutine) → the caller.
	// The provider's own bytes are tapped too, for the drift observer.
	raw := &respTap{headLimit: usageTapHeadLimit, tailLimit: usageTapTailLimit}
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		a.toChatChunks(pipeFlusher{pw}, io.TeeReader(resp.Body, tapWriter{raw}), via, reply)
	}()
	tap := &respTap{headLimit: usageTapHeadLimit, tailLimit: usageTapTailLimit}
	chunks := io.TeeReader(pr, tapWriter{tap})
	out := flushWriter{w: w, rc: http.NewResponseController(w)}
	switch {
	case stream && to == translate.OpenAI:
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(resp.StatusCode)
		copyFlushing(out, chunks)
	case stream:
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(resp.StatusCode)
		translate.OpenAIStreamToAnthropic(out, chunks, reply)
	default:
		whole := collectChunks(via, chunks, reply.Tools)
		status := resp.StatusCode
		// A provider can stream an error event inside an HTTP 200. The collected
		// body is then an error, not an answer, so the caller must not see 200.
		if status < 400 && isErrorBody(whole) {
			status = http.StatusBadGateway
		}
		switch {
		case to == translate.Anthropic:
			if b, err := translate.OpenAIResponseToAnthropic(whole, reply); err == nil {
				whole = b
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write(whole)
	}
	// Close the read end rather than drain it. On a normal finish the reader is
	// already at EOF; on a client disconnect a drain would block on the producer
	// still reading a slow upstream, so close it and let the deferred
	// resp.Body.Close release that goroutine.
	pr.Close()
	a.recordUsage(a.respLog(resp), connID, keyIDOf(resp), tap.bytes(), "")
	if resp.StatusCode < 300 && watched(provider) {
		a.drift.Observe(drift.Response, provider, path, raw.bytes(), true)
	}
}

// isErrorBody reports whether a JSON body is an error envelope: a top-level
// "error" key, which a provider streams instead of a completion when it fails.
func isErrorBody(b []byte) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return false
	}
	_, ok := m["error"]
	return ok
}

// toChatChunks converts a provider's event stream to Chat Completions chunks.
func (a *api) toChatChunks(dst translate.Flusher, src io.Reader, via string, reply translate.Reply) {
	switch via {
	case translate.Antigravity:
		translate.GeminiStreamToOpenAI(dst, src, &a.sigs)
	case translate.Anthropic:
		translate.AnthropicStreamToOpenAI(dst, src, reply)
	case translate.Responses:
		translate.ResponsesStreamToOpenAI(dst, src)
	case translate.Zen:
		translate.ZenStreamToOpenAI(dst, src, reply.Tools)
	case translate.ZenResponses:
		translate.ZenResponsesStreamToOpenAI(dst, src, reply.Tools)
	default:
		io.Copy(dst, src)
	}
}

// wholeToClient converts a whole (non-streamed) response.
func wholeToClient(body []byte, via, to string, reply translate.Reply) ([]byte, error) {
	hub := body
	if via == translate.Anthropic {
		var err error
		if hub, err = translate.AnthropicResponseToOpenAI(body); err != nil {
			return nil, err
		}
	}
	switch to {
	case translate.Anthropic:
		return translate.OpenAIResponseToAnthropic(hub, reply)
	}
	return hub, nil
}

func copyFlushing(dst flushWriter, src io.Reader) error {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			dst.Flush()
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// pipeFlusher lets a stream converter write into a pipe.
type pipeFlusher struct{ w *io.PipeWriter }

func (p pipeFlusher) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p pipeFlusher) Flush() error                { return nil }

// tapWriter feeds a respTap from a TeeReader.
type tapWriter struct{ t *respTap }

func (t tapWriter) Write(p []byte) (int, error) { t.t.write(p); return len(p), nil }

// flushWriter writes to the caller and flushes each write, so a translated
// stream reaches the caller as it is produced.
type flushWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func (f flushWriter) Write(p []byte) (int, error) { return f.w.Write(p) }

// Flush ignores a writer that cannot flush; the bytes still arrive at the end.
func (f flushWriter) Flush() error { f.rc.Flush(); return nil }

// anyAnthropic reports whether one of the accounts speaks the Anthropic shape
// over a real Anthropic endpoint.
//
// dia speaks the shape but is reached through internal/diabridge, which is a
// local bridge to Dia's own agent rather than Anthropic's API. It has no hosted
// web search or server tools behind it, so it must not count here: counting it
// leaves every Claude Code client asking this setup for a server-side search
// tool that nothing will answer.
func (a *api) anyAnthropic(targets []store.Connection) bool {
	for _, c := range targets {
		p, ok := a.providerFor(c)
		if !ok || p.ID == "dia" {
			continue
		}
		if shapeOf(p) == translate.Anthropic {
			return true
		}
	}
	return false
}

// countTokensEstimate answers Anthropic's count_tokens for a provider that has
// no such endpoint, with the usual four characters per token. Clients use it to
// size a context, so an estimate serves them better than an error.
func countTokensEstimate(w http.ResponseWriter, body []byte) {
	writeJSON(w, map[string]any{"input_tokens": translate.EstimateTokens(body)})
}

// collectChunks folds chat chunks into one answer. The free tier's own answer
// carries more than the plain fold keeps (reasoning under every name, kept
// fields), so it has its own.
func collectChunks(via string, chunks io.Reader, rename ...map[string]string) []byte {
	if via == translate.Zen || via == translate.ZenResponses {
		return translate.CollectZenStream(chunks, rename...)
	}
	return translate.CollectOpenAIStream(chunks)
}

// sendWithRecovery sends one account's call and recovers what that account
// alone can recover: Copilot's refusal of a model on /chat/completions, a stale
// exchanged bearer, and a revoked OAuth token, refreshed once. An error means
// the account is skipped. A failed first send is logged and releases the Zen
// session; a failed resend is not, as the first answer already settled both.
func (a *api) sendWithRecovery(fc *failoverCall, acc accountTry, call *upstreamCall) (*http.Response, error) {
	// An account parked for failing is reached only when every account is, and
	// is answered without a call: the caller learns how long to wait.
	if resp, ok := a.overloadAnswer(acc.conn.ID, refusalModel(fc, acc)); ok {
		return resp, nil
	}
	resp, err := a.sendLogged(fc.r, acc.p, acc.conn, call.path, acc.secret, call.send, acc.model)
	if err != nil {
		a.logFor(fc.r.Context()).Warn("proxy.account.fail", "connection", acc.conn.ID, "err", err)
		a.releaseZenSession(fc.r)
		return nil, err
	}
	if resp, err = a.retryResponsesOnly(fc, acc, call, resp); err != nil {
		return nil, err
	}
	if resp, err = a.retryUnauthorized(fc, acc, call, resp); err != nil {
		return nil, err
	}
	a.noteRefusal(fc, acc, resp)
	return a.retryZenRateLimit(fc, acc, call, resp)
}

// noteRefusal records what a refusal taught the next request, once every retry that
// one account can do has run out: a 429 parks the account until the moment the
// provider named, a 401 clears that park, because a refused credential is not a
// spent quota and a refreshed one must be tried again, and every answer counts
// toward the overload park (noteOverload).
func (a *api) noteRefusal(fc *failoverCall, acc accountTry, resp *http.Response) {
	a.noteOverload(fc.r.Context(), acc.conn, refusalModel(fc, acc), resp)
	if resp.StatusCode == http.StatusUnauthorized {
		// A refused credential is not a spent quota, so every park this account
		// holds must go: a 401 says the account itself cannot answer, which is a
		// reason to try it again rather than to keep it out of rotation.
		a.parks.forgetAll(acc.conn.ID)
		return
	}
	if resp.StatusCode != http.StatusTooManyRequests {
		return
	}
	a.parkAccount(acc.conn, refusalModel(fc, acc), resp)
}

// refusalModel is the model a park is kept under: the one the account was asked
// for, else the one the caller's body names.
func refusalModel(fc *failoverCall, acc accountTry) string {
	if acc.model != "" {
		return acc.model
	}
	model, _ := bodyModel(fc.body)
	return model
}

// retryResponsesOnly handles Copilot answering some models only on /responses,
// which it says with a 400: the model is remembered and the call is built and
// sent again, there. A rebuild that fails leaves the closed refusal in place.
func (a *api) retryResponsesOnly(fc *failoverCall, acc accountTry, call *upstreamCall, resp *http.Response) (*http.Response, error) {
	if acc.p.Exchange != "copilot" || resp.StatusCode != http.StatusBadRequest || fc.client == "" || call.path == "responses" {
		return resp, nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if !isResponsesOnly(b) {
		resp.Body = io.NopCloser(bytes.NewReader(b))
		return resp, nil
	}
	resp.Body.Close()
	copilotResponsesModels.Store(acc.model, true)
	next, err := a.buildUpstreamCall(fc, acc)
	*call = next
	if err != nil {
		return resp, nil
	}
	call.send = filterFor(a, acc.p, acc.conn.Provider, call.send)
	return a.sendLogged(fc.r, acc.p, acc.conn, call.path, acc.secret, call.send, acc.model)
}

// retryUnauthorized resends a call the upstream refused with 401: once with a
// freshly exchanged bearer (Copilot), then once with a force-refreshed OAuth
// token, which recovers a token revoked before its recorded expiry.
func (a *api) retryUnauthorized(fc *failoverCall, acc accountTry, call *upstreamCall, resp *http.Response) (*http.Response, error) {
	ctx, id := fc.r.Context(), acc.conn.ID
	var err error
	if resp.StatusCode == http.StatusUnauthorized && acc.p.Exchange != "" {
		a.dropExchanged(id)
		if fresh, xerr := a.exchanged(ctx, acc.p, id, secret0(a, fc.r, id)); xerr == nil {
			resp.Body.Close()
			if resp, err = a.sendLogged(fc.r, acc.p, acc.conn, call.path, fresh, call.send, acc.model); err != nil {
				return nil, err
			}
		}
	}
	if resp.StatusCode == http.StatusUnauthorized && a.isOAuth(id) {
		if fresh, ok := a.forceRefresh(ctx, id); ok {
			// For a provider that exchanges its token (Copilot), the upstream
			// wants the exchanged bearer, not the renewed OAuth token; send the
			// raw one and it answers 401 again.
			if acc.p.Exchange != "" {
				a.dropExchanged(id)
				if ex, eerr := a.exchanged(ctx, acc.p, id, fresh); eerr == nil {
					fresh = ex
				}
			}
			resp.Body.Close()
			if resp, err = a.sendLogged(fc.r, acc.p, acc.conn, call.path, fresh, call.send, acc.model); err != nil {
				return nil, err
			}
		}
	}
	return resp, nil
}

var zenRetryBackoff = 1500 * time.Millisecond

// retryZenRateLimit releases a burned session and tries once more on a 429 when
// there is no other account to fail over to.
func (a *api) retryZenRateLimit(fc *failoverCall, acc accountTry, call *upstreamCall, resp *http.Response) (*http.Response, error) {
	if acc.p.API != translate.Zen || resp.StatusCode != http.StatusTooManyRequests {
		return resp, nil
	}
	a.releaseZenSession(fc.r)
	if fc.targetCount > 1 {
		return resp, nil
	}
	resp.Body.Close()
	select {
	case <-time.After(zenRetryBackoff):
	case <-fc.r.Context().Done():
		return nil, fc.r.Context().Err()
	}
	next, err := a.buildUpstreamCall(fc, acc)
	if err != nil {
		return nil, err
	}
	*call = next
	call.send = filterFor(a, acc.p, acc.conn.Provider, call.send)
	return a.sendLogged(fc.r, acc.p, acc.conn, call.path, acc.secret, call.send, acc.model)
}

// relayAnswer writes an account's answer to the caller, in the caller's shape
// and naming the model the caller asked for, prefix included. The deferred
// close of the answer's body runs after relayVia has closed its pipe, which
// releases a producer still reading a slow upstream.
func (a *api) relayAnswer(fc *failoverCall, acc accountTry, call upstreamCall, resp *http.Response, injected bool) {
	defer resp.Body.Close()
	w := fc.w
	if acc.variant != "" {
		// The model that answered, when ccw chose it (a level variant).
		w.Header().Set("X-Ccw-Model", acc.variant)
	}
	callerModel, _ := fc.r.Context().Value(callerModelKey{}).(string)
	out, finish := w, func() {}
	switch {
	case call.to == "" && fc.client != "":
		out, finish = newReplyEditor(w, callerModel, acc.model, injected)
	case call.to == translate.OpenAI:
		out, finish = newReplyEditor(w, callerModel, acc.model, false)
	}
	switch {
	case call.to != "":
		a.relayVia(out, resp, acc.conn.ID, call.to, call.via, fc.stream, fc.reply, acc.conn.Provider, call.path)
	case acc.p.API == translate.Zen && call.path == "systemone" && resp.StatusCode == http.StatusOK:
		a.relayZenSystemOne(out, resp, acc.conn.ID)
	default:
		a.relayObserved(out, resp, acc.conn.ID, acc.conn.Provider, call.path)
	}
	finish()
}
