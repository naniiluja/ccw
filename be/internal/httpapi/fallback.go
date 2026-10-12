package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/naniiluja/ccw/internal/store"
	"github.com/naniiluja/ccw/internal/upstream"
)

// A fallback chain names, for a model, the models to try when every account of
// it has failed with a transient error. The config lives in the settings table
// under fallbackKey as one JSON object:
//
//	{"groq/llama-3.3-70b-versatile":["cerebras/llama-3.3-70b","groq/qwen-qwq"]}
//
// The key is the model as the request names it (after request-class routing);
// each target is a "<provider>/<model>". A chain is read from its own key only:
// a target's own chain is not followed, so a loop cannot form. Hosted web search
// and the tools ccw runs itself stay with the model that was asked: they are
// answered inside one failover call, so a fallback only ever sees an upstream
// failure.

// fallbackKey is the settings key that holds the fallback chains.
const fallbackKey = "fallback"

const (
	// maxFallbackDepth is the most models a chain may name, and the most that
	// are tried after the first.
	maxFallbackDepth = 5
	// maxFallbackModels is the most models that may have a chain.
	maxFallbackModels = 100
)

// fallbacks reads the stored chains; a missing or broken config maps nothing.
func (a *api) fallbacks(ctx context.Context) map[string][]string {
	out := map[string][]string{}
	if v, _ := a.store.GetSetting(fallbackKey); v != "" {
		if err := json.Unmarshal([]byte(v), &out); err != nil {
			a.logFor(ctx).Warn("proxy.fallback.config.bad", "err", err)
			return map[string][]string{}
		}
	}
	return out
}

// fallbackStatus reports whether an answer with this status hands the request
// to the next model: the statuses failover retries on another account
// (upstream.RetryableStatus), and 502, which is what ccw answers when every
// account failed on the network. A business error (400, 401, 403, 404) is the
// caller's to see, not a reason to ask another model.
func fallbackStatus(code int) bool {
	return upstream.RetryableStatus(code) || code == http.StatusBadGateway
}

// fallbackWriter hands the answer to the real writer unless it is a failure
// that a later model may cure: such an answer, header and body, is dropped.
// Anything else, a stream included, passes through live. The last model's
// writer is final and never drops, so the caller sees its real answer.
type fallbackWriter struct {
	real    http.ResponseWriter
	hdr     http.Header
	final   bool
	status  int
	dropped bool
}

func newFallbackWriter(w http.ResponseWriter, final bool) *fallbackWriter {
	return &fallbackWriter{real: w, hdr: w.Header().Clone(), final: final}
}

func (f *fallbackWriter) Header() http.Header { return f.hdr }

func (f *fallbackWriter) WriteHeader(code int) {
	if f.status != 0 {
		return
	}
	f.status = code
	if !f.final && fallbackStatus(code) {
		f.dropped = true
		return
	}
	dst := f.real.Header()
	for k := range dst {
		if _, ok := f.hdr[k]; !ok {
			delete(dst, k)
		}
	}
	for k, v := range f.hdr {
		dst[k] = v
	}
	f.real.WriteHeader(code)
}

func (f *fallbackWriter) Write(p []byte) (int, error) {
	if f.status == 0 {
		f.WriteHeader(http.StatusOK)
	}
	if f.dropped {
		return len(p), nil
	}
	return f.real.Write(p)
}

// Flush lets a stream reach the caller as it arrives.
func (f *fallbackWriter) Flush() {
	if f.dropped {
		return
	}
	if fl, ok := f.real.(http.Flusher); ok {
		fl.Flush()
	}
}

// Unwrap lets http.ResponseController reach the real writer.
func (f *fallbackWriter) Unwrap() http.ResponseWriter { return f.real }

// fallbackStep is one model of the chain that can be tried: its request and
// the accounts that serve it.
type fallbackStep struct {
	req     v1Request
	targets []store.Connection
}

// fallbackSteps resolves the models after req.model that a request may fall
// back to, in order. A model already named, a model that no account serves,
// one switched off in ccw and one the caller's key may not use are skipped.
func (a *api) fallbackSteps(r *http.Request, req v1Request) []fallbackStep {
	chain := a.fallbacks(r.Context())[req.model]
	tried := map[string]bool{req.model: true}
	var steps []fallbackStep
	for _, m := range chain {
		if len(steps) == maxFallbackDepth {
			break
		}
		if tried[m] {
			continue
		}
		tried[m] = true
		body, ok := setModel(req.body, m)
		if !ok {
			continue
		}
		sub := v1Request{body: body, original: req.original, model: m}
		targets, refusal := a.selectTargets(r, &sub)
		if refusal != nil {
			a.logFor(r.Context()).Info("proxy.fallback.skip", "from", req.model, "to", m, "status", refusal.status)
			continue
		}
		steps = append(steps, fallbackStep{req: sub, targets: targets})
	}
	return steps
}

// failoverChain runs the request against its model, then against each model of
// its fallback chain while the answer is a transient failure. The caller sees
// the answer of the model that gave one, named as that model.
func (a *api) failoverChain(w http.ResponseWriter, r *http.Request, req v1Request, targets []store.Connection, start int) {
	steps := a.fallbackSteps(r, req)
	if len(steps) == 0 {
		a.failover(w, withCallerModel(r, req.model), req.body, targets, start)
		return
	}
	log := a.logFor(r.Context())
	from := req.model
	all := append([]fallbackStep{{req: req, targets: targets}}, steps...)
	for i, st := range all {
		last := i == len(all)-1
		// A model whose every account is parked would only be answered with
		// the park, so a later model is asked at once; the last one is always
		// asked, so the caller gets a real answer.
		if !last && a.allParked(st.targets, st.req.body) {
			log.Info("proxy.fallback.parked", "model", st.req.model)
			continue
		}
		if i > 0 {
			log.Info("proxy.fallback.start", "from", from, "to", st.req.model)
		}
		ts, at := targets, start
		if i > 0 {
			ts, at = a.startFor(st.req.model, st.targets)
		}
		fw := newFallbackWriter(w, last)
		a.failover(fw, withCallerModel(r, st.req.model), st.req.body, ts, at)
		if i > 0 {
			log.Info("proxy.fallback.done", "from", from, "to", st.req.model, "status", fw.status, "answered", !fw.dropped)
		}
		if !fw.dropped {
			return
		}
	}
}

// allParked reports whether every account that serves the request's model is
// held out for it until a reset, or until it stops failing.
func (a *api) allParked(targets []store.Connection, body []byte) bool {
	model, _ := bodyModel(body)
	for _, c := range targets {
		if a.spentUntil(c.ID, model).IsZero() {
			return false
		}
	}
	return len(targets) > 0
}

// withCallerModel names the model that answers in the reply the caller gets.
func withCallerModel(r *http.Request, model string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), callerModelKey{}, model))
}

// getFallback serves the stored chains.
func (a *api) getFallback(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, a.fallbacks(r.Context()))
}

// setFallback replaces the chains. Every target is a "<provider>/<model>" of a
// known provider, a chain holds at most maxFallbackDepth of them, none twice
// and none its own source. An empty chain is dropped.
func (a *api) setFallback(w http.ResponseWriter, r *http.Request) {
	var in map[string][]string
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil || in == nil {
		writeError(w, http.StatusBadRequest, "bad json")
		return
	}
	if len(in) > maxFallbackModels {
		writeError(w, http.StatusBadRequest, "too many models have a chain")
		return
	}
	out := map[string][]string{}
	for src, chain := range in {
		if src == "" || strings.ContainsAny(src, " \t\r\n") {
			writeError(w, http.StatusBadRequest, "a model is a name with no whitespace")
			return
		}
		if len(chain) > maxFallbackDepth {
			writeError(w, http.StatusBadRequest, "a chain holds at most 5 models")
			return
		}
		seen := map[string]bool{src: true}
		for _, m := range chain {
			if !a.validRouteModel(m) || seen[m] {
				writeError(w, http.StatusBadRequest, "a chain is distinct \"<provider>/<model>\" of known providers, none the model itself")
				return
			}
			seen[m] = true
		}
		if len(chain) > 0 {
			out[src] = chain
		}
	}
	raw, _ := json.Marshal(out)
	if err := a.store.SetSetting(fallbackKey, string(raw)); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot save")
		return
	}
	writeJSON(w, out)
}
