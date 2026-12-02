package main

import (
	"net"
	"net/http"
	"sync"
	"time"
)

const apiBodyLimit = 1 << 20

func limitAPIRequestBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > apiBodyLimit {
			writeError(w, http.StatusRequestEntityTooLarge, "request is too large")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, apiBodyLimit)
		next.ServeHTTP(w, r)
	})
}

// Limit client attempts and bound total bcrypt work, including behind a shared proxy.
type authLimiter struct {
	mu       sync.Mutex
	resetAt  time.Time
	attempts map[string]int
	total    int
}

func (limiter *authLimiter) allow(client string, now time.Time) bool {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if !now.Before(limiter.resetAt) {
		limiter.resetAt = now.Add(time.Minute)
		limiter.attempts = make(map[string]int)
		limiter.total = 0
	}
	if limiter.attempts[client] >= 15 || limiter.total >= 90 {
		return false
	}
	limiter.attempts[client]++
	limiter.total++
	return true
}

func (limiter *authLimiter) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		client, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			client = r.RemoteAddr
		}
		if !limiter.allow(client, time.Now()) {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "too many sign-in or registration attempts; try again in a minute")
			return
		}
		next(w, r)
	}
}
