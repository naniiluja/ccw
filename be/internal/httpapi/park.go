package httpapi

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/naniiluja/ccw/internal/store"
)

// Parking an account whose provider has run out of room for a model.
//
// A 429 means this account cannot answer this model right now. Without a record
// of that, every later request tries it again, pays the round trip, and gets the
// same refusal: one account with a spent quota slows every request behind it and
// still answers none. A parked account is skipped until the moment the provider
// itself named, and is then tried again as if nothing had happened.
//
// Two sources say when that moment is, and either alone is enough. A provider that
// reports its quota gives a window ccw already cached: when the model's window is
// spent, the window's own reset time is the moment. A provider that reports no
// quota says it in the answer instead, in Retry-After. OpenCode Zen is the second
// kind: it has no quota endpoint, and its free tier answers 429 with a Retry-After
// that counts down to the top of the next UTC day.
//
// Neither is trusted forever. A reset time in the past is not a park, and a
// missing or unparsable one parks nothing, so an account is never put aside for
// good over a header ccw did not understand.

// parkMax is how long one Retry-After can hold an account. A provider that asks
// for longer than this is either wrong or has dropped the account rather than its
// quota, and an account parked for a day would look like a broken gateway.
const parkMax = 12 * time.Hour

// park is when one account is held out of rotation, and until when. The key is an
// account and a model: an account can answer one model and be spent for another.
//
// held is the quota park a 429 sets. strikes and over are the overload park: the
// recent 5xx and 529 answers of an account, and the park they earned once enough
// of them came close together. The two are kept apart so a 401, which clears the
// quota park, and the overload count never step on each other.
type park struct {
	mu      sync.Mutex
	held    map[string]time.Time
	strikes map[string][]time.Time
	over    map[string]overloadPark
}

// overloadPark is one account held out after it kept failing, with the
// x-should-retry its provider sent on the answer that parked it.
type overloadPark struct {
	until       time.Time
	shouldRetry string
}

func newPark() park {
	return park{held: map[string]time.Time{}, strikes: map[string][]time.Time{}, over: map[string]overloadPark{}}
}

func parkKey(connID, model string) string { return connID + "\x00" + model }

// until answers when the account's park for the model runs out, or the zero time
// when it is not parked: past that moment the entry is dropped, so the map holds
// no account forever.
func (p *park) until(connID, model string) time.Time {
	key := parkKey(connID, model)
	p.mu.Lock()
	defer p.mu.Unlock()
	at, ok := p.held[key]
	if !ok {
		return time.Time{}
	}
	if !at.After(time.Now()) {
		delete(p.held, key)
		return time.Time{}
	}
	return at
}

// set parks an account until a moment. A moment in the past parks nothing.
func (p *park) set(connID, model string, at time.Time) {
	if !at.After(time.Now()) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held == nil {
		p.held = map[string]time.Time{}
	}
	p.held[parkKey(connID, model)] = at
}

// forget drops one park, for a model whose refusal turned out to be something else.
func (p *park) forget(connID, model string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.held, parkKey(connID, model))
}

// forgetAll drops every park an account holds, for a 401: the account's credential
// is the problem, not its quota, so no model of it may stay out of rotation over a
// 429 another model once earned.
func (p *park) forgetAll(connID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.held {
		if id, _, ok := strings.Cut(k, "\x00"); ok && id == connID {
			delete(p.held, k)
		}
	}
}

// parkFromQuota reads the quota ccw already cached for the account, with no read
// of the provider: a request must not wait on a quota endpoint to learn that an
// account it was going to skip is spent. Zero when the quota is not spent, or when
// no window says it is.
func (a *api) parkFromQuota(connID, model string) time.Time {
	a.quota.mu.Lock()
	q, ok := a.quota.m[connID]
	a.quota.mu.Unlock()
	if !ok {
		return time.Time{}
	}
	if left := quotaLeft(q, model); left < 0 || left > 0 {
		return time.Time{}
	}
	var until time.Time
	for _, w := range q.Windows {
		if w.UsedPct < 100 || w.ResetAt == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, w.ResetAt); err == nil && t.After(until) {
			until = t
		}
	}
	if !until.After(time.Now()) {
		return time.Time{}
	}
	return until
}

// parkFromHeader reads Retry-After, in the two forms RFC 9110 allows: a number of
// seconds, or an HTTP date. Anything else, and anything past parkMax, parks
// nothing.
func parkFromHeader(h http.Header) time.Time {
	raw := strings.TrimSpace(h.Get("Retry-After"))
	if raw == "" {
		return time.Time{}
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return time.Time{}
		}
		d := time.Duration(secs) * time.Second
		if d > parkMax {
			d = parkMax
		}
		return time.Now().Add(d)
	}
	at, err := http.ParseTime(raw)
	if err != nil {
		return time.Time{}
	}
	// A date that has passed names no moment to wait for, so it parks nothing.
	if !at.After(time.Now()) {
		return time.Time{}
	}
	return at
}

// parkAccount holds an account out of rotation for a model after its provider
// answered 429. The header is read first: it is what the provider just said about
// this request, where the cached quota was read before the 429 arrived and may be
// older than it.
func (a *api) parkAccount(conn store.Connection, model string, resp *http.Response) {
	if resp.StatusCode != http.StatusTooManyRequests {
		return
	}
	if model == "" {
		return
	}
	until := parkFromHeader(resp.Header)
	if until.IsZero() {
		until = a.parkFromQuota(conn.ID, model)
	}
	if until.IsZero() {
		return
	}
	a.parks.set(conn.ID, model, until)
	a.logFor(context.Background()).Info("proxy.account.park",
		"connection", conn.ID, "provider", conn.Provider, "model", model, "until", until.UTC().Format(time.RFC3339))
}

// spentUntil is when the account is held out for the model, from a Retry-After
// the provider just sent or from a quota ccw already cached. The zero time means
// it is not parked.
func (a *api) spentUntil(connID, model string) time.Time {
	if model == "" {
		return time.Time{}
	}
	if at := a.parks.until(connID, model); !at.IsZero() {
		return at
	}
	if at := a.parks.overloadedUntil(connID, model); !at.IsZero() {
		return at
	}
	return a.parkFromQuota(connID, model)
}

// skipSpent drops the attempts whose account is parked for the model until its
// reset. When every account is parked they are all kept, so the caller gets the
// provider's own answer instead of ccw's guess that nothing could answer: a
// gateway that answers "no usable account" for a provider that would have said
// why is worse than one that relays the truth.
func (a *api) skipSpent(attempts []attempt, model string) []attempt {
	kept := make([]attempt, 0, len(attempts))
	for _, at := range attempts {
		m := model
		if at.model != "" {
			m = at.model
		}
		if a.spentUntil(at.conn.ID, m).IsZero() {
			kept = append(kept, at)
		}
	}
	if len(kept) == 0 {
		return attempts
	}
	return kept
}

// Parking an account that keeps failing.
//
// A 5xx or a 529 is the provider, or the account behind it, falling over rather
// than running out of quota. One such answer says little, so the account stays in
// rotation; a run of them close together says the next request will fail the same
// way, and pays a round trip to learn it. That account is parked for a while, and
// that holds with one account as well: a lone account that is down answers the
// caller at once with how long to wait, instead of failing slowly every time.
//
// Only an answer whose status reached ccw is counted. A stream that breaks after
// bytes reached the caller ends the request there, so the failure is never
// recorded against an account tried after it.
//
// The constants are named and not configurable on purpose: no caller has asked to
// tune them, and every knob is one more thing that can be set wrong.
const (
	// overloadThreshold failures inside overloadWindow park the account.
	overloadThreshold = 3
	overloadWindow    = time.Minute
	// overloadCooldown is the park when the provider names no usable moment.
	overloadCooldown = 30 * time.Second
	// overloadMax caps a Retry-After on a failure: a provider that is down is
	// tried again within minutes whatever it says, so a park never outlives that.
	overloadMax = 5 * time.Minute
	// callerRetryMax caps the Retry-After ccw hands its caller. Claude Code stops
	// retrying on a Retry-After above 60 seconds, so a longer one turns a short
	// outage into a failed session.
	callerRetryMax = 60 * time.Second
)

// overloadStatus reports an answer that counts as a strike: every 5xx, which
// includes Anthropic's 529 overloaded.
func overloadStatus(code int) bool { return code >= 500 && code <= 599 }

// strike records one failure of the account for the model at a moment, and
// reports whether the failures inside overloadWindow have reached the threshold.
// Reaching it resets the count, so the park that follows starts a fresh one.
func (p *park) strike(connID, model string, at time.Time) bool {
	key := parkKey(connID, model)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.strikes == nil {
		p.strikes = map[string][]time.Time{}
	}
	var recent []time.Time
	for _, t := range p.strikes[key] {
		if at.Sub(t) < overloadWindow {
			recent = append(recent, t)
		}
	}
	recent = append(recent, at)
	if len(recent) >= overloadThreshold {
		delete(p.strikes, key)
		return true
	}
	p.strikes[key] = recent
	return false
}

// clearStrikes forgets the failures of the account for the model: it answered,
// so the run that would have parked it is over.
func (p *park) clearStrikes(connID, model string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.strikes, parkKey(connID, model))
}

// strikeCount is how many failures are counted against the account for the model.
func (p *park) strikeCount(connID, model string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.strikes[parkKey(connID, model)])
}

// overload parks the account for the model until a moment, keeping the
// x-should-retry its provider sent. A moment in the past parks nothing.
func (p *park) overload(connID, model string, until time.Time, shouldRetry string) {
	if !until.After(time.Now()) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.over == nil {
		p.over = map[string]overloadPark{}
	}
	p.over[parkKey(connID, model)] = overloadPark{until: until, shouldRetry: shouldRetry}
}

// overloaded answers the overload park of the account for the model, and false
// when there is none. Past its moment the entry is dropped.
func (p *park) overloaded(connID, model string) (overloadPark, bool) {
	key := parkKey(connID, model)
	p.mu.Lock()
	defer p.mu.Unlock()
	op, ok := p.over[key]
	if !ok {
		return overloadPark{}, false
	}
	if !op.until.After(time.Now()) {
		delete(p.over, key)
		return overloadPark{}, false
	}
	return op, true
}

// overloadedUntil is when the overload park of the account for the model runs
// out, or the zero time when it is not parked.
func (p *park) overloadedUntil(connID, model string) time.Time {
	op, _ := p.overloaded(connID, model)
	return op.until
}

// overloadUntil is how long a failing account is parked: until the provider's
// Retry-After when it is usable, else overloadCooldown, never past overloadMax.
func overloadUntil(h http.Header) time.Time {
	now := time.Now()
	until := parkFromHeader(h)
	if until.IsZero() {
		return now.Add(overloadCooldown)
	}
	if limit := now.Add(overloadMax); until.After(limit) {
		return limit
	}
	return until
}

// callerRetryAfter is the Retry-After, in whole seconds, ccw sends its caller for
// a park that runs out at until: rounded up, at least one, at most callerRetryMax.
func callerRetryAfter(until, now time.Time) int {
	d := min(until.Sub(now), callerRetryMax)
	secs := int((d + time.Second - 1) / time.Second)
	return max(secs, 1)
}

// noteOverload counts an account's answer toward the overload park. A success
// clears the count, a 5xx or 529 is a strike, and the strike that reaches the
// threshold parks the account and rewrites the answer's Retry-After to what the
// caller may wait. Any other answer leaves the count alone: a 429 is the quota
// park's, and another 4xx is the caller's own fault, not the account's.
func (a *api) noteOverload(ctx context.Context, conn store.Connection, model string, resp *http.Response) {
	if model == "" {
		return
	}
	if resp.StatusCode < 400 {
		a.parks.clearStrikes(conn.ID, model)
		return
	}
	if !overloadStatus(resp.StatusCode) || !a.parks.strike(conn.ID, model, time.Now()) {
		return
	}
	until := overloadUntil(resp.Header)
	a.parks.overload(conn.ID, model, until, resp.Header.Get("X-Should-Retry"))
	resp.Header.Set("Retry-After", strconv.Itoa(callerRetryAfter(until, time.Now())))
	a.logFor(ctx).Warn("proxy.account.overload.park",
		"connection", conn.ID, "provider", conn.Provider, "model", model,
		"status", resp.StatusCode, "until", until.UTC().Format(time.RFC3339))
}

// overloadAnswer is the answer for an account under an overload park, made with
// no call upstream. It reaches the caller only when every account for the model
// is parked (skipSpent keeps them all then), and the caller is better served by
// how long to wait than by one more round trip to a provider that is down. It
// carries the provider's own x-should-retry, untouched, when it sent one.
func (a *api) overloadAnswer(connID, model string) (*http.Response, bool) {
	op, ok := a.parks.overloaded(connID, model)
	if !ok {
		return nil, false
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Retry-After", strconv.Itoa(callerRetryAfter(op.until, time.Now())))
	if op.shouldRetry != "" {
		h.Set("X-Should-Retry", op.shouldRetry)
	}
	body := `{"error":{"message":"the account keeps failing and is parked; retry later","type":"overloaded_error"}}`
	return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: h,
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}, true
}
