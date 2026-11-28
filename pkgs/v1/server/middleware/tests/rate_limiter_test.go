package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

func TestGlobalRateLimiterAllows(t *testing.T) {
	mw := middleware.GlobalRateLimiter(100, 10)
	wrapped := mw(testHandler())

	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestGlobalRateLimiterRejects(t *testing.T) {
	mw := middleware.GlobalRateLimiter(1, 1)
	wrapped := mw(testHandler())

	rr1 := httptest.NewRecorder()
	wrapped.ServeHTTP(rr1, httptest.NewRequest("GET", "/", nil))
	assert.Equal(t, http.StatusOK, rr1.Code)

	rr2 := httptest.NewRecorder()
	wrapped.ServeHTTP(rr2, httptest.NewRequest("GET", "/", nil))
	assert.Equal(t, http.StatusTooManyRequests, rr2.Code)
	assert.Equal(t, "1", rr2.Header().Get("Retry-After"))
}

// ssmRequest builds a request carrying an X-Amz-Target header.
func ssmRequest(action string) *http.Request {
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("X-Amz-Target", "AmazonSSM."+action)
	return req
}

func TestPerActionRateLimiterAllows(t *testing.T) {
	mw, cleanup := middleware.PerActionRateLimiter(100, 10)
	defer cleanup()
	wrapped := mw(testHandler())

	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, ssmRequest("GetParameter"))
	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestPerActionRateLimiterRejects(t *testing.T) {
	mw, cleanup := middleware.PerActionRateLimiter(1, 1)
	defer cleanup()
	wrapped := mw(testHandler())

	rr1 := httptest.NewRecorder()
	wrapped.ServeHTTP(rr1, ssmRequest("GetParameter"))
	assert.Equal(t, http.StatusOK, rr1.Code)

	rr2 := httptest.NewRecorder()
	wrapped.ServeHTTP(rr2, ssmRequest("GetParameter"))
	assert.Equal(t, http.StatusTooManyRequests, rr2.Code)

	// Separate limiter per action
	rr3 := httptest.NewRecorder()
	wrapped.ServeHTTP(rr3, ssmRequest("PutParameter"))
	assert.Equal(t, http.StatusOK, rr3.Code)

	// Requests without a target header are not limited
	rr4 := httptest.NewRecorder()
	wrapped.ServeHTTP(rr4, httptest.NewRequest("GET", "/agent/v1/poll", nil))
	assert.Equal(t, http.StatusOK, rr4.Code)
}

func TestPerActionRateLimiterRefills(t *testing.T) {
	mw, cleanup := middleware.PerActionRateLimiter(100, 1)
	defer cleanup()
	wrapped := mw(testHandler())

	rr1 := httptest.NewRecorder()
	wrapped.ServeHTTP(rr1, ssmRequest("GetParameter"))
	assert.Equal(t, http.StatusOK, rr1.Code)

	time.Sleep(20 * time.Millisecond)

	rr2 := httptest.NewRecorder()
	wrapped.ServeHTTP(rr2, ssmRequest("GetParameter"))
	assert.Equal(t, http.StatusOK, rr2.Code)
}

func TestPerQueueRateLimiterAllows(t *testing.T) {
	mw, cleanup := middleware.PerQueueRateLimiter(100, 10)
	defer cleanup()
	wrapped := mw(testHandler())

	rr := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/123456789012/my-queue", nil)
	wrapped.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestPerQueueRateLimiterRejects(t *testing.T) {
	mw, _ := middleware.PerQueueRateLimiter(1, 1)
	wrapped := mw(testHandler())

	// First request for queue-a should pass
	rr1 := httptest.NewRecorder()
	req1 := httptest.NewRequest("GET", "/123456789012/queue-a", nil)
	wrapped.ServeHTTP(rr1, req1)
	assert.Equal(t, http.StatusOK, rr1.Code)

	// Second request for queue-a immediately should be rejected
	rr2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "/123456789012/queue-a", nil)
	wrapped.ServeHTTP(rr2, req2)
	assert.Equal(t, http.StatusTooManyRequests, rr2.Code)

	// First request for queue-b should pass (separate limiter)
	rr3 := httptest.NewRecorder()
	req3 := httptest.NewRequest("GET", "/123456789012/queue-b", nil)
	wrapped.ServeHTTP(rr3, req3)
	assert.Equal(t, http.StatusOK, rr3.Code)
}

func TestPerQueueRateLimiterRefills(t *testing.T) {
	mw, cleanup := middleware.PerQueueRateLimiter(100, 1)
	defer cleanup()
	wrapped := mw(testHandler())

	// First request passes
	rr1 := httptest.NewRecorder()
	req1 := httptest.NewRequest("GET", "/123456789012/q", nil)
	wrapped.ServeHTTP(rr1, req1)
	assert.Equal(t, http.StatusOK, rr1.Code)

	// Wait for token refill
	time.Sleep(20 * time.Millisecond)

	// Second request should pass after refill
	rr2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "/123456789012/q", nil)
	wrapped.ServeHTTP(rr2, req2)
	assert.Equal(t, http.StatusOK, rr2.Code)
}

func TestPerKeyRateLimiterCustomKey(t *testing.T) {
	mw, cleanup := middleware.PerKeyRateLimiter(1, 1, func(r *http.Request) string {
		return r.Header.Get("X-Tenant")
	})
	defer cleanup()
	wrapped := mw(testHandler())

	rr1 := httptest.NewRecorder()
	req1 := httptest.NewRequest("GET", "/", nil)
	req1.Header.Set("X-Tenant", "acme")
	wrapped.ServeHTTP(rr1, req1)
	assert.Equal(t, http.StatusOK, rr1.Code)

	// Same key rejected
	rr2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "/", nil)
	req2.Header.Set("X-Tenant", "acme")
	wrapped.ServeHTTP(rr2, req2)
	assert.Equal(t, http.StatusTooManyRequests, rr2.Code)

	// Different key has its own bucket
	rr3 := httptest.NewRecorder()
	req3 := httptest.NewRequest("GET", "/", nil)
	req3.Header.Set("X-Tenant", "other")
	wrapped.ServeHTTP(rr3, req3)
	assert.Equal(t, http.StatusOK, rr3.Code)

	// Requests with no key are allowed through
	rr4 := httptest.NewRecorder()
	wrapped.ServeHTTP(rr4, httptest.NewRequest("GET", "/", nil))
	assert.Equal(t, http.StatusOK, rr4.Code)
}

func TestExtractAction(t *testing.T) {
	tests := []struct {
		target   string
		expected string
	}{
		{"AmazonSSM.GetParameter", "GetParameter"},
		{"AmazonSSM.", ""},
		{"GetParameter", ""},
		{"", ""},
	}

	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			assert.Equal(t, tt.expected, middleware.ExtractAction(tt.target))
		})
	}
}

func TestExtractQueueName(t *testing.T) {
	tests := []struct {
		path     string
		expected string
	}{
		{"/123456789012/my-queue", "my-queue"},
		{"/123456789012/my-queue?Action=SendMessage", "my-queue"},
		{"/000000000000/test.fifo", "test.fifo"},
		{"/", ""},
		{"/onlyone", ""},
		{"", ""},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			result := middleware.ExtractQueueName(tt.path)
			assert.Equal(t, tt.expected, result)
		})
	}
}
