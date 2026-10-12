// Package diabridge puts ccw between Dia's bundled Claude Code CLI and the
// handler process Dia spawns for it.
//
// Dia reaches its model in five hops: the bundled claude binary sends plain
// JSON to a handler-local HTTP server, the handler forwards the turn over IPC to
// the Dia app, and only the app encrypts it for the network. The bridge sits on
// the first hop, so it sees the plaintext body and the credential that hop
// carries.
//
// Dia rebuilds that gateway for every chat turn, on a fresh port with a fresh
// token. The patched handler writes both to a file and the bridge re-reads it on
// each request instead of caching, so a new turn in Dia refreshes ccw's
// credential with no manual step.
package diabridge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/naniiluja/ccw/internal/websearch"
)

// Defaults for the two listening addresses. The front is the one Dia's claude
// is pointed at; the back is the one ccw's dia provider calls.
const (
	DefaultFrontAddr = "127.0.0.1:20139"
	DefaultBackAddr  = "127.0.0.1:20140"
)

// defaultPortFile is where scripts/dia-patch.sh tells the handler to leave the
// gateway it built.
const defaultPortFile = "/tmp/dia-handler.json"

// portFileEnv overrides that path. Tests set it so they never touch Dia's real
// file.
const portFileEnv = "DIA_HANDLER_PORT_FILE"

// endpointPath is the shape Dia's handler expects. Dia reaches its model
// through Vertex, whose raw prediction endpoint requires streaming.
const endpointPath = "v1/projects/p/locations/l/publishers/anthropic/models/%s:streamRawPredict"

// maxBody bounds the request the back face reads, matching the ceiling ccw
// applies to a Messages call.
const maxBody = 32 << 20

// maxErrBody bounds the refusal body the bridge reads from the handler. A
// refusal is a short JSON object, so anything larger is cut rather than held.
const maxErrBody = 1 << 20

// Default deadlines of the handler hop. Each Bridge carries its own copy in
// timings, so a test can shorten them on one bridge without touching the rest.
const (
	// defaultHeaderTimeout bounds the wait for the handler's headers; a silent
	// handler is a dead turn and the caller is answered 503 to fail over.
	defaultHeaderTimeout = 30 * time.Second
	// defaultFirstByteTimeout bounds the wait for the first body byte after a
	// 200; the model may think long and pings keep the stream alive meanwhile.
	defaultFirstByteTimeout = 2 * time.Minute
	// defaultPingInterval is the ping cadence before the first byte; Claude
	// Code drops a stream idle for 20 seconds, so it stays well under that.
	defaultPingInterval = 10 * time.Second
)

// timings are the deadlines of one Bridge's handler hop.
type timings struct{ header, firstByte, ping time.Duration }

// noHandlerMsg is what ccw sees when no gateway is live.
//
// Recovery has already tried to build one, so this answers a machine where the
// attempt cannot land: macOS has not let osascript drive the interface, or Dia
// is closed. Both are fixed by hand, so the message names the hand step first.
// It holds nothing JSON escapes, so a caller can match it without decoding.
const noHandlerMsg = "dia handler not ready: send 'bridge' in a Dia chat and pick the second suggestion (Privacy and Security, Accessibility must allow osascript to control this computer for ccw to do it by itself)"

// probeTimeout bounds the liveness dial of a gateway port. A live handler
// answers a local connect immediately, so anything slower is a dead one.
const probeTimeout = 250 * time.Millisecond

// errNoHandler reports that no live gateway is on file.
var errNoHandler = errors.New(noHandlerMsg)

// gateway is the port/token pair the patched handler leaves behind for one turn
// of Dia's chat. The token is the bare key it generated; handler compares
// requests against `Bearer <token>`.
type gateway struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

// Bridge proxies Dia's claude traffic and answers ccw. The zero value is not
// usable; call New.
type Bridge struct {
	front, back *http.Server

	mu        sync.Mutex
	lastModel string
	// prefixes holds, per model, the digest of each top-level block of the last
	// back-face request: enough to say where the next one stops matching.
	prefixes map[string][]string

	frontAddr string
	backAddr  string
	portFile  string
	recover   *recoverer
	timing    timings
	client    *http.Client

	// ctx is cancelled by Close and bounds background recovery. recovering is
	// set while one front-face recovery runs, so a burst of requests starts one.
	ctx        context.Context
	cancel     context.CancelFunc
	recovering atomic.Bool

	// search is the search service ccw runs for a client whose model cannot
	// search on its own. It is the same service every other provider gets, so
	// a ccw with an Antigravity account serves web search to Dia too.
	search websearch.Searcher
}

// New returns a Bridge that reads gateway files from the default path.
func New() *Bridge {
	ctx, cancel := context.WithCancel(context.Background())
	t := timings{defaultHeaderTimeout, defaultFirstByteTimeout, defaultPingInterval}
	return &Bridge{portFile: portFilePath(), recover: newRecoverer(), timing: t, client: newHandlerClient(t.header), ctx: ctx, cancel: cancel}
}

// newHandlerClient returns the client for the handler hop. It is its own
// client rather than http.DefaultClient so the header deadline applies to this
// hop only, and it never goes through a proxy: the handler is on loopback.
// There is no overall timeout, because a long answer streams for minutes.
func newHandlerClient(header time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.ResponseHeaderTimeout = header
	return &http.Client{Transport: tr}
}

// Start binds both addresses and begins serving. Both listeners are bound
// before either server is started, so a failure on the second address does not
// leave the front half running.
func (b *Bridge) Start(frontAddr, backAddr string) error {
	if frontAddr == "" {
		frontAddr = DefaultFrontAddr
	}
	if backAddr == "" {
		backAddr = DefaultBackAddr
	}
	b.portFile = portFilePath()

	frontLn, err := net.Listen("tcp", frontAddr)
	if err != nil {
		return fmt.Errorf("dia bridge front listen %s: %w", frontAddr, err)
	}
	backLn, err := net.Listen("tcp", backAddr)
	if err != nil {
		_ = frontLn.Close()
		return fmt.Errorf("dia bridge back listen %s: %w", backAddr, err)
	}
	b.frontAddr = frontLn.Addr().String()
	b.backAddr = backLn.Addr().String()

	frontMux := http.NewServeMux()
	frontMux.HandleFunc("/", b.forwardToHandler)
	backMux := http.NewServeMux()
	backMux.HandleFunc("POST /v1/messages", b.messages)
	backMux.HandleFunc("GET /health", b.health)

	b.front = &http.Server{Handler: frontMux, ReadHeaderTimeout: 10 * time.Second}
	b.back = &http.Server{Handler: backMux, ReadHeaderTimeout: 10 * time.Second}

	go func() { _ = b.front.Serve(frontLn) }()
	go func() { _ = b.back.Serve(backLn) }()
	return nil
}

// forwardToHandler is the front face: Dia's claude dials it instead of the
// handler. Every header crosses untouched, Authorization included, so the
// handler still sees the credential claude was given and still authenticates it.
func (b *Bridge) forwardToHandler(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil {
		body, _ := io.ReadAll(io.LimitReader(r.Body, maxBody))
		// Dia's own claude declares the search tool too, and its gateway
		// refuses it the same way, so the front runs the same search the back
		// does. Nothing else is rewritten here: this client already speaks the
		// gateway's tool names.
		body = b.runSearch(r.Context(), body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		r.Header.Set("Content-Length", strconv.Itoa(len(body)))
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			if model, ok := modelFromPath(pr.In.URL.Path); ok {
				b.mu.Lock()
				b.lastModel = model
				b.mu.Unlock()
			}
			g, err := b.gateway()
			if err != nil {
				// Dia's own chat reached here but no gateway is alive, which
				// means the turn that would have built one is over. Recovery is
				// started from here as well as from the back face: this is the
				// request that proves Dia is mid-turn, so a keystroke lands
				// while its chat box is showing rather than being typed into
				// whatever happens to be on screen.
				if b.recovering.CompareAndSwap(false, true) {
					go func() {
						defer b.recovering.Store(false)
						if b.recover.waitFor(b.ctx, b.portFile) {
							slog.Info("dia.recover.front")
						}
					}()
				}
				// Leaving Out.URL without a host sends the request to
				// ErrorHandler, which answers 503 instead of dialing a
				// stale port.
				return
			}
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = net.JoinHostPort("127.0.0.1", strconv.Itoa(g.Port))
			pr.Out.Host = pr.Out.URL.Host
			pr.SetURL(pr.Out.URL)
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// No gateway file, or the gateway's handler has exited, or
			// there's a proxying error (e.g. disconnected).
			fmt.Fprintf(os.Stderr, "ReverseProxy ErrorHandler: %v\n", err)
			writeErr(w, http.StatusServiceUnavailable, noHandlerMsg)
		},
	}
	proxy.ServeHTTP(w, r)
}

// messages is the back face: ccw's entry point. It builds the Vertex-shaped path
// Dia's handler expects, attaches the credential of the current turn, and
// streams the reply back without parsing it.
func (b *Bridge) messages(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	model, _ := parsed["model"].(string)
	if model == "" {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	// The handler pulls the model out of the path with ([^:]+), so a colon
	// here would land the request on a different endpoint.
	if strings.Contains(model, ":") {
		writeErr(w, http.StatusBadRequest, "model must not contain a colon")
		return
	}
	if !isSupportedDiaModel(model) {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("unsupported dia model %q: the gateway only serves %s", model, strings.Join(diaModels, ", ")))
		return
	}
	// No gateway means the last Dia turn ended, which took its listener with it.
	// Rather than turn the caller away, ask Dia for a new one and use it: the
	// wait sits inside this request, so the caller still sees one normal answer.
	g, err := b.liveGateway(r.Context())
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, noHandlerMsg)
		return
	}

	// The search runs first, on the bytes as the caller wrote them: it
	// recognises the client's own spelling of the search tool, and the
	// gateway refuses that tool outright, so ccw runs the search here rather
	// than sending a tool the handler turn would die on.
	attribution := attributionSHA(parsed)
	body, renamed := b.prepare(r.Context(), body)
	// A fresh map: decoding into the old one would keep the keys prepare
	// removed, such as tools no Dia tool stands for.
	parsed = nil
	if json.Unmarshal(body, &parsed) != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	// Ensure Vertex AI Anthropic version is present in the payload.
	if _, ok := parsed["anthropic_version"]; !ok {
		parsed["anthropic_version"] = "vertex-2023-10-16"
	}
	b.logPrefix(model, attribution, parsed)
	reverse := reverseMapping(renamed)

	isStream, _ := parsed["stream"].(bool)
	// Dia's Vertex gateway only serves streamRawPredict; non-streaming callers
	// are served by assembling the SSE chunks back into standard Messages JSON.
	parsed["stream"] = true

	outBody, err := json.Marshal(parsed)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "cannot marshal body")
		return
	}

	target := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort("127.0.0.1", strconv.Itoa(g.Port)),
		Path:   fmt.Sprintf(endpointPath, model),
	}
	out, err := http.NewRequestWithContext(r.Context(), http.MethodPost, target.String(), bytes.NewReader(outBody))
	if err != nil {
		writeErr(w, http.StatusBadGateway, "cannot build handler request")
		return
	}
	out.Header.Set("Content-Type", "application/json")
	out.Header.Set("Authorization", bearer(g.Token))
	out.Header.Set("Anthropic-Version", "vertex-2023-10-16")
	// Dia's Vertex endpoint takes no Anthropic-Beta header and rejects beta
	// flags with an HTTP 400.
	resp, err := b.client.Do(out)
	// A dial failure means the turn that built this gateway is over, and a
	// handler that takes the connection but sends no headers in time is a turn
	// that died without closing it. Answering 503 keeps ccw's failover moving:
	// it retries 503 and moves to the next account, while a 502 is neither
	// retried nor a known-bad upstream.
	if err != nil {
		var nerr net.Error
		if errors.As(err, &nerr) && nerr.Timeout() {
			slog.Warn("diabridge.handler.timeout", "phase", "headers", "model", model,
				"timeout_ms", b.timing.header.Milliseconds())
		}
		writeErr(w, http.StatusServiceUnavailable, noHandlerMsg)
		return
	}
	defer resp.Body.Close()

	if isStream {
		relayStream(r.Context(), w, resp, reverse, b.timing)
		return
	}

	// Non-streaming caller: assemble the SSE chunks into a standard Anthropic response.
	assembled, status, err := assembleSSE(resp, reverse)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "dia stream parse error: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(assembled)
}

// relayStream hands a streaming caller the handler's reply as it is produced.
// Tool names come back in Dia's spelling, so the stream is rewritten line by
// line; every other byte crosses untouched.
//
// Headers are already sent once the stream starts, so a failure after that
// point can only be reported inside the stream: a cut, or a handler that never
// starts, ends with the Anthropic error event a client reads as a dropped turn.
func relayStream(ctx context.Context, w http.ResponseWriter, resp *http.Response, reverse map[string]string, tm timings) {
	copyHeader(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	flush := writerFlusher{w}
	src := io.Reader(resp.Body)
	if len(reverse) > 0 {
		src = &restoredBody{body: resp.Body, reverse: reverse}
	}
	got, ok := awaitFirstChunk(ctx, w, src, resp, tm)
	if !ok {
		return
	}
	buf := make([]byte, 32*1024)
	for {
		if len(got.data) > 0 {
			if _, werr := w.Write(got.data); werr != nil {
				return
			}
			flush.Flush()
		}
		if got.err != nil {
			if !errors.Is(got.err, io.EOF) && ctx.Err() == nil {
				slog.Warn("diabridge.stream.cut", "err", got.err.Error())
				writeStreamError(w, "dia handler closed the stream mid-answer")
			}
			return
		}
		n, err := src.Read(buf)
		got = chunkRead{data: buf[:n], err: err}
	}
}

// chunkRead is one read of the handler's stream.
type chunkRead struct {
	data []byte
	err  error
}

// awaitFirstChunk waits for the handler's first byte. Until it comes, the
// caller of a successful stream is sent a ping every tm.ping, because
// Claude Code drops a stream that stays silent for 20 seconds while the model
// may think for longer. It reports false when the wait ended without data: the
// caller left, or the handler stayed silent past tm.firstByte, in which
// case the caller is told with an error event.
func awaitFirstChunk(ctx context.Context, w http.ResponseWriter, src io.Reader, resp *http.Response, tm timings) (chunkRead, bool) {
	got := make(chan chunkRead, 1)
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := src.Read(buf)
			if n > 0 || err != nil {
				got <- chunkRead{data: buf[:n], err: err}
				return
			}
		}
	}()
	ticker := time.NewTicker(tm.ping)
	defer ticker.Stop()
	deadline := time.NewTimer(tm.firstByte)
	defer deadline.Stop()
	for {
		select {
		case first := <-got:
			return first, true
		case <-ticker.C:
			if resp.StatusCode == http.StatusOK {
				_, _ = io.WriteString(w, "event: ping\ndata: {\"type\":\"ping\"}\n\n")
				writerFlusher{w}.Flush()
			}
		case <-deadline.C:
			slog.Warn("diabridge.handler.timeout", "phase", "first_byte",
				"timeout_ms", tm.firstByte.Milliseconds())
			// Closing the body unblocks the read still waiting on it.
			_ = resp.Body.Close()
			writeStreamError(w, "dia handler sent nothing before the deadline")
			return chunkRead{}, false
		case <-ctx.Done():
			_ = resp.Body.Close()
			return chunkRead{}, false
		}
	}
}

// writeStreamError ends a stream with the error event Anthropic sends when a
// turn fails mid-stream. overloaded_error is the type a client retries, which
// is what a dropped Dia turn calls for.
func writeStreamError(w http.ResponseWriter, msg string) {
	data, _ := json.Marshal(map[string]any{
		"type":  "error",
		"error": map[string]string{"type": "overloaded_error", "message": msg},
	})
	_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", data)
	writerFlusher{w}.Flush()
}

// sseBlock is one content block of the reply being assembled.
//
// The handler streams a Vertex-shaped reply in which content arrives as indexed
// blocks: content_block_start names the type, each content_block_delta carries
// a text_delta or a thinking_delta for that index, and content_block_stop
// closes it. Dia's own request asks for adaptive thinking, so blocks are
// reassembled in order rather than flattened into one string.
type sseBlock struct {
	kind      string
	toolName  string
	toolInput strings.Builder
	thinking  strings.Builder
	text      strings.Builder
	signature strings.Builder
}

// sseMessage is the part of a message_start event that belongs in the reply.
type sseMessage struct {
	ID    string `json:"id"`
	Model string `json:"model"`
	Role  string `json:"role"`
	Usage struct {
		InputTokens int `json:"input_tokens"`
	} `json:"usage"`
}

// sseContentBlock is the part of a content_block_start event that describes the
// block it opens.
type sseContentBlock struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

// sseDelta is the delta an event carries. A content_block_delta reads the part
// that grows one block, a message_delta the stop reason, so both share a type.
type sseDelta struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	Thinking    string `json:"thinking"`
	Signature   string `json:"signature"`
	PartialJSON string `json:"partial_json"`
	StopReason  string `json:"stop_reason"`
}

// sseEvent is one decoded data line of the stream.
type sseEvent struct {
	Type         string          `json:"type"`
	Index        int             `json:"index"`
	Message      sseMessage      `json:"message"`
	ContentBlock sseContentBlock `json:"content_block"`
	Delta        sseDelta        `json:"delta"`
	Usage        struct {
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// sseAssembly holds what the events seen so far have said about the reply.
//
// A stream that was cut before its message_delta, or that failed mid-answer,
// still has to become a valid Messages object, so the fields start at values
// that keep the object complete on their own.
type sseAssembly struct {
	msgID      string
	model      string
	role       string
	stopReason string
	inTokens   int
	outTokens  int
	blocks     []*sseBlock
}

// newSSEAssembly returns an assembly carrying the defaults a Messages reply
// needs, which are what a turn that never reported them is answered with.
func newSSEAssembly() *sseAssembly {
	return &sseAssembly{role: "assistant", stopReason: "end_turn"}
}

// assembleSSE reads Anthropic SSE events from an HTTP response and packages
// them into a non-streaming Anthropic Messages response.
func assembleSSE(resp *http.Response, reverse map[string]string) ([]byte, int, error) {
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrBody))
		return raw, resp.StatusCode, nil
	}
	scanner := bufio.NewScanner(resp.Body)
	// One data line can carry a whole tool input or a long text delta, far past
	// the scanner's 64 KiB default, so a line may grow as large as a request.
	scanner.Buffer(make([]byte, 64<<10), maxBody)
	assembly := newSSEAssembly()
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event sseEvent
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event) != nil {
			continue
		}
		assembly.consume(event)
	}
	if err := scanner.Err(); err != nil {
		return nil, 0, err
	}
	raw, err := json.Marshal(assembly.message(reverse))
	return raw, http.StatusOK, err
}

// consume folds one event into the assembly. An event the reply does not need,
// such as a ping that holds the stream open or a content_block_stop that closes
// a block already collected, leaves it untouched.
func (a *sseAssembly) consume(event sseEvent) {
	switch event.Type {
	case "message_start":
		a.msgID = event.Message.ID
		a.model = event.Message.Model
		if event.Message.Role != "" {
			a.role = event.Message.Role
		}
		a.inTokens = event.Message.Usage.InputTokens
	case "content_block_start", "content_block_delta":
		blk := a.blockAt(event.Index)
		if event.Type == "content_block_start" {
			openBlock(blk, event.ContentBlock)
			return
		}
		writeDelta(blk, event.Delta)
	case "message_delta":
		if event.Delta.StopReason != "" {
			a.stopReason = event.Delta.StopReason
		}
		if event.Usage.OutputTokens != 0 {
			a.outTokens = event.Usage.OutputTokens
		}
	}
}

// blockAt returns the block an index names, creating it when the index is new or
// when the stream jumped over it and only a delta names it. An index whose start
// was lost still collects its text, and the gap stays empty so later blocks keep
// the position the stream gave them.
func (a *sseAssembly) blockAt(index int) *sseBlock {
	for len(a.blocks) <= index {
		a.blocks = append(a.blocks, nil)
	}
	if a.blocks[index] == nil {
		a.blocks[index] = &sseBlock{kind: "text"}
	}
	return a.blocks[index]
}

// openBlock records what a content_block_start says about the block it opens. An
// event with no type leaves the default text kind in place, because that is the
// shape a block of plain text arrives in.
func openBlock(blk *sseBlock, cb sseContentBlock) {
	if kind := cb.Type; kind != "" {
		blk.kind = kind
	}
	blk.toolName = cb.Name
}

// writeDelta folds one content_block_delta into the block it names. The delta
// type says which part of the block grows, and a type naming none of them
// carries text.
func writeDelta(blk *sseBlock, delta sseDelta) {
	switch delta.Type {
	case "thinking_delta":
		blk.kind = "thinking"
		blk.thinking.WriteString(delta.Thinking)
	case "signature_delta":
		blk.signature.WriteString(delta.Signature)
	case "input_json_delta":
		blk.toolInput.WriteString(delta.PartialJSON)
	default:
		blk.text.WriteString(delta.Text)
	}
}

// content turns the blocks collected so far into the reply's content array,
// leaving out an index the stream never filled.
func (a *sseAssembly) content(reverse map[string]string) []map[string]any {
	content := make([]map[string]any, 0, len(a.blocks))
	for _, blk := range a.blocks {
		if blk == nil {
			continue
		}
		item, ok := contentItem(blk, len(content), reverse)
		if !ok {
			continue
		}
		content = append(content, item)
	}
	return content
}

// contentItem packages one block as a content entry of the reply. It reports
// false for a block that has nothing to show, so a text block the model opened
// and never wrote does not become an empty entry the caller would read as
// content.
func contentItem(blk *sseBlock, index int, reverse map[string]string) (map[string]any, bool) {
	switch blk.kind {
	case "thinking":
		item := map[string]any{"type": "thinking", "thinking": blk.thinking.String()}
		if blk.signature.Len() > 0 {
			item["signature"] = blk.signature.String()
		}
		return item, true
	case "tool_use":
		name := blk.toolName
		if original, ok := reverse[name]; ok {
			name = original
		}
		// An upstream that stops mid-tool would leave invalid JSON, so a
		// block that never completed becomes an empty object rather than a
		// parse error the caller cannot act on.
		input := json.RawMessage(blk.toolInput.String())
		if len(input) == 0 || !json.Valid(input) {
			input = json.RawMessage("{}")
		}
		return map[string]any{
			"type":  "tool_use",
			"id":    toolUseID(blk.toolName, index),
			"name":  name,
			"input": input,
		}, true
	case "redacted_thinking":
		return map[string]any{"type": "redacted_thinking", "data": ""}, true
	default:
		if blk.text.Len() == 0 {
			return nil, false
		}
		return map[string]any{"type": "text", "text": blk.text.String()}, true
	}
}

// message packages everything the stream said into one non-streaming Messages
// reply.
func (a *sseAssembly) message(reverse map[string]string) map[string]any {
	return map[string]any{
		"id":          a.msgID,
		"type":        "message",
		"role":        a.role,
		"model":       a.model,
		"content":     a.content(reverse),
		"stop_reason": a.stopReason,
		"usage": map[string]int{
			"input_tokens":  a.inTokens,
			"output_tokens": a.outTokens,
		},
	}
}

// toolUseID gives an assembled tool_use block an id when the stream did not
// carry one. Anthropic requires the field, and a caller matches the result back
// to this block by id, so it has to be stable for a given position.
func toolUseID(name string, index int) string {
	return fmt.Sprintf("toolu_ccw_%s_%d", name, index)
}

// health reports which gateway is live and which model last crossed the front
// hop, so one call says whether both halves of the bridge work. It answers 503
// when no gateway is live: the bridge itself is up, but it has nothing to talk
// to until Dia runs a chat turn.
func (b *Bridge) health(w http.ResponseWriter, r *http.Request) {
	port := 0
	g, err := b.gateway()
	if err == nil {
		port = g.Port
	}
	status := http.StatusOK
	if port == 0 {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]any{
		"ok":          port != 0,
		"handlerPort": port,
		"frontModel":  b.FrontModel(),
	})
}

// gateway reads the current port/token pair. It is re-read on every call because
// Dia regenerates both on each chat turn; caching either would leave ccw sending
// a credential the handler no longer accepts.
//
// A pair on file is not a live gateway: Dia's handler builds one gateway per
// chat turn and exits with that turn, so the file survives its listener. The
// port is dialled before the pair is trusted, which is a single local connect
// and keeps a stale file from reading as a working provider.
func (b *Bridge) gateway() (gateway, error) {
	g, err := readGateway(b.portFile)
	if err != nil {
		return gateway{}, err
	}
	if !listening(g.Port) {
		return gateway{}, errNoHandler
	}
	return g, nil
}

// liveGateway is the gateway a back-face request should use. When there is
// none, it asks Dia to build one and waits for it, so a caller arriving right
// after a turn ended is served instead of refused.
//
// The wait is bounded and cancellable: a caller that gives up, or a machine
// that cannot drive Dia's UI, still gets the ordinary 503 and the message that
// says what to type by hand.
func (b *Bridge) liveGateway(ctx context.Context) (gateway, error) {
	g, err := b.gateway()
	if err == nil {
		return g, nil
	}
	if b.recover.waitFor(ctx, b.portFile) {
		return b.gateway()
	}
	return gateway{}, errNoHandler
}

// readGateway parses the port/token pair the patched handler left behind. A
// file that is missing, unreadable, or not a complete pair means there is no
// gateway to talk to.
func readGateway(path string) (gateway, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return gateway{}, errNoHandler
	}
	var g gateway
	if json.Unmarshal(raw, &g) != nil || g.Port == 0 || g.Token == "" {
		return gateway{}, errNoHandler
	}
	return g, nil
}

// listening reports whether something still accepts a connection on a loopback
// port. Dia's handler holds the port only for the turn it built it for.
func listening(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), probeTimeout)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// FrontModel is the model Dia's claude last asked for, empty when no turn has
// crossed the front hop yet.
func (b *Bridge) FrontModel() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastModel
}

// digest is the first 12 hex characters of the SHA-256 of v's JSON encoding,
// which is canonical because encoding/json sorts map keys.
func digest(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:12]
}

// attributionSHA digests the attribution block of a caller's request, empty
// when the request has none. The back face strips it, so it is read first.
func attributionSHA(req map[string]any) string {
	if system, _ := req["system"].([]any); len(system) > 0 && isAttribution(system[0]) {
		return digest(system[0])
	}
	return ""
}

// blocksOf reads a string or a list of content as a list of blocks.
func blocksOf(content any) []any {
	switch c := content.(type) {
	case string:
		return []any{map[string]any{"type": "text", "text": c}}
	case []any:
		return c
	}
	return nil
}

// logPrefix records how stable the prompt prefix of a back-face request is, for
// the prompt cache. It logs counts and short digests, never request content.
// first_diff is the index of the first top-level block (tools, then system
// blocks, then message blocks) that differs from the previous request for the
// same model, or -1 when this request only extends that one.
func (b *Bridge) logPrefix(model, attribution string, req map[string]any) {
	tools, _ := req["tools"].([]any)
	system := blocksOf(req["system"])
	messages, _ := req["messages"].([]any)
	blocks := slices.Concat(tools, system)
	for _, m := range messages {
		mm, _ := m.(map[string]any)
		blocks = append(blocks, blocksOf(mm["content"])...)
	}
	digests := make([]string, len(blocks))
	points, ttl1h := 0, 0
	for i, blk := range blocks {
		digests[i] = digest(blk)
		bm, _ := blk.(map[string]any)
		if cc, ok := bm["cache_control"].(map[string]any); ok {
			points++
			if cc["ttl"] == "1h" {
				ttl1h++
			}
		}
	}
	b.mu.Lock()
	prev := b.prefixes[model]
	if b.prefixes == nil {
		b.prefixes = map[string][]string{}
	}
	b.prefixes[model] = digests
	b.mu.Unlock()
	diff := -1
	for i := range min(len(prev), len(digests)) {
		if prev[i] != digests[i] {
			diff = i
			break
		}
	}
	if diff < 0 && len(digests) < len(prev) {
		diff = len(digests)
	}
	slog.Info("diabridge.cache.prefix", "model", model, "tools_count", len(tools),
		"tools_sha", digest(tools), "system_sha", digest(system), "attribution_sha", attribution,
		"thinking_sha", digest(req["thinking"]), "messages", len(messages), "first_diff", diff,
		"cache_points", points, "ttl_1h_points", ttl1h)
}

// bearer turns the key the handler wrote into the header value it compares
// against. Handler matches `Bearer <key>` exactly, so any prefix is stripped
// and the canonical one put back: a lowercase or missing prefix would make the
// handler answer 401 on every call.
func bearer(token string) string {
	key := token
	if i := strings.IndexByte(key, ' '); i > 0 && strings.EqualFold(key[:i], "bearer") {
		key = strings.TrimLeft(key[i+1:], " ")
	}
	return "Bearer " + key
}

// portFilePath is the file the patched handler writes the gateway to.
func portFilePath() string {
	if p := os.Getenv(portFileEnv); p != "" {
		return p
	}
	return defaultPortFile
}

// Addr is the front address Dia's claude is pointed at.
func (b *Bridge) Addr() string { return b.frontAddr }

// BackAddr is the address ccw's dia provider calls.
func (b *Bridge) BackAddr() string { return b.backAddr }

// Close stops both listeners.
func (b *Bridge) Close() error {
	if b.cancel != nil {
		b.cancel()
	}
	var first error
	for _, s := range []*http.Server{b.front, b.back} {
		if s == nil {
			continue
		}
		if err := s.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// writerFlusher flushes after every chunk so a streaming reply reaches ccw as it
// is produced instead of at the end.
type writerFlusher struct{ w http.ResponseWriter }

func (f writerFlusher) Flush() {
	if fl, ok := f.w.(http.Flusher); ok {
		fl.Flush()
	}
}

// copyHeader copies response headers, dropping the ones that describe a
// connection of the handler's own.
func copyHeader(dst, src http.Header) {
	for k, vs := range src {
		switch strings.ToLower(k) {
		case "connection", "keep-alive", "transfer-encoding", "content-length":
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

// writeJSON answers with a JSON body and status.
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writeErr answers with a JSON error body.
func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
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
