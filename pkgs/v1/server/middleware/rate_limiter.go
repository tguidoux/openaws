package middleware

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// KeyFunc extracts the rate-limiting key for a request (e.g. the API action
// or the queue name). Requests for which it returns an empty string are not
// limited by the per-key limiter.
type KeyFunc func(r *http.Request) string

// GlobalRateLimiter creates a middleware that limits the total request rate
// across all requests using a single token bucket.
// When the rate is exceeded, it responds with 429 Too Many Requests.
func GlobalRateLimiter(rps float64, burst int) Middleware {
	limiter := rate.NewLimiter(rate.Limit(rps), burst)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !limiter.Allow() {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// PerKeyRateLimiter creates a middleware that limits the request rate per
// key returned by keyFunc (e.g. per API action or per queue). Each key gets
// its own token bucket, mirroring AWS's per-API/per-queue throttling.
// Requests whose key is empty are allowed through (e.g. non-API endpoints).
// When the rate is exceeded, it responds with 429 Too Many Requests.
// A background goroutine periodically removes idle limiters to prevent
// unbounded memory growth. The goroutine is stopped when the returned
// cleanup function is called.
func PerKeyRateLimiter(rps float64, burst int, keyFunc KeyFunc) (Middleware, func()) {
	var (
		mu       sync.Mutex
		limiters = make(map[string]*rate.Limiter)
		stop     = make(chan struct{})
	)

	// Clean up idle limiters every 5 minutes to prevent unbounded growth.
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				mu.Lock()
				// Remove limiters that have fully replenished their burst budget,
				// meaning they haven't been used recently.
				for name, l := range limiters {
					if l.Tokens() >= float64(burst) {
						delete(limiters, name)
					}
				}
				mu.Unlock()
			case <-stop:
				return
			}
		}
	}()

	getLimiter := func(key string) *rate.Limiter {
		mu.Lock()
		defer mu.Unlock()
		l, exists := limiters[key]
		if !exists {
			l = rate.NewLimiter(rate.Limit(rps), burst)
			limiters[key] = l
		}
		return l
	}

	mw := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := keyFunc(r)
			if key == "" {
				next.ServeHTTP(w, r)
				return
			}

			limiter := getLimiter(key)
			if !limiter.Allow() {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}

	cleanup := func() { close(stop) }
	return mw, cleanup
}

// PerActionRateLimiter limits the request rate per AWS API action. The action
// is extracted from the X-Amz-Target header (<Service>.<Action>). Each action
// gets its own token bucket, mirroring AWS's per-API throttling. Requests
// without an X-Amz-Target header (e.g. agent or data channel endpoints) are
// not limited.
func PerActionRateLimiter(rps float64, burst int) (Middleware, func()) {
	return PerKeyRateLimiter(rps, burst, func(r *http.Request) string {
		return ExtractAction(r.Header.Get("X-Amz-Target"))
	})
}

// PerQueueRateLimiter limits the request rate per queue. The queue name is
// extracted from the URL path (/{accountId}/{queueName}). Each queue gets its
// own token bucket. Requests without a queue in the path (e.g. health
// checks, ListQueues) are not limited.
func PerQueueRateLimiter(rps float64, burst int) (Middleware, func()) {
	return PerKeyRateLimiter(rps, burst, func(r *http.Request) string {
		return ExtractQueueName(r.URL.Path)
	})
}

// ExtractAction parses the action name from an X-Amz-Target header value
// such as "AmazonSSM.GetParameter" or "AmazonSQS.SendMessage". Returns
// empty string when the header is missing or malformed.
func ExtractAction(target string) string {
	idx := strings.LastIndex(target, ".")
	if idx < 0 || idx == len(target)-1 {
		return ""
	}
	return target[idx+1:]
}

// ExtractQueueName parses the queue name from an SQS URL path.
// SQS paths follow the pattern /{accountId}/{queueName}.
// Returns empty string if the path doesn't match.
func ExtractQueueName(path string) string {
	// Strip query string
	if idx := strings.Index(path, "?"); idx >= 0 {
		path = path[:idx]
	}

	// Strip leading slash
	path = strings.TrimPrefix(path, "/")

	// Split into segments
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return ""
	}

	// parts[0] = accountId, parts[1] = queueName
	queueName := parts[1]
	if queueName == "" {
		return ""
	}

	return queueName
}
