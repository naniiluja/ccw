package upstream

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRetryableStatusTable pins the one list of statuses ccw retries, for both
// of its callers: the retry inside one provider call, and the move to the next
// account in failover. The two lists used to disagree, so every status that
// decided them is named here.
func TestRetryableStatusTable(t *testing.T) {
	cases := []struct {
		name string
		code int
		want bool
	}{
		{"an answer is not retried", http.StatusOK, false},
		{"a malformed request is not retried", http.StatusBadRequest, false},
		{"a refused credential is not retried", http.StatusUnauthorized, false},
		{"an unknown path is not retried", http.StatusNotFound, false},
		{"a conflict is retried", http.StatusConflict, true},
		{"a rate limit is retried", http.StatusTooManyRequests, true},
		{"a server fault is retried", http.StatusInternalServerError, true},
		{"a bad gateway is not retried", http.StatusBadGateway, false},
		{"an unavailable upstream is retried", http.StatusServiceUnavailable, true},
		{"anthropic overloaded is not retried", 529, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RetryableStatus(tc.code); got != tc.want {
				t.Errorf("RetryableStatus(%d) = %v, want %v", tc.code, got, tc.want)
			}
		})
	}
}

// TestDoRetriesATransientConflict pins the retry half of the 409 decision: a
// conflict is retried inside one provider call, which it was not before the two
// lists became one.
func TestDoRetriesATransientConflict(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 2 {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()

	req, _ := http.NewRequest("POST", srv.URL, strings.NewReader("body"))
	resp, err := Do(context.Background(), req, 2)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2: a conflict is a transient clash, not a fault of the request", calls)
	}
}

func TestDoRetriesOnTransientStatuses(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	}))
	defer srv.Close()

	req, _ := http.NewRequest("POST", srv.URL, strings.NewReader("body"))
	resp, err := Do(context.Background(), req, 3)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	if calls != 3 {
		t.Errorf("calls = %d, want 3", calls)
	}
}

func TestDoDoesNotRetryOnClientError(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	req, _ := http.NewRequest("POST", srv.URL, strings.NewReader("body"))
	resp, err := Do(context.Background(), req, 3)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	if calls != 1 {
		t.Errorf("calls = %d, want 1: a 400 is the caller's fault and must not be retried", calls)
	}
}
