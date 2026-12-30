package middleware

import "net/http"

// QueuedRequests returns how many requests wait for a concurrency slot of the
// bucket of req.
func (rl *RateLimiter) QueuedRequests(req *http.Request) int {
	key, _, _ := rl.bucketFor(req)

	return len(rl.getEntry(key).concurQueue)
}
