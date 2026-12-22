package service

import (
	"strconv"
	"testing"
	"time"
)

// The bucket map stays bounded when more addresses than it can hold call within a minute, and an address
// that used its burst is still refused.
func TestRateLimiterStaysBounded(t *testing.T) {
	rl := newRateLimiter(1, 2)
	for i := 0; i < rlMaxBuckets+50; i++ {
		rl.allow("ip" + strconv.Itoa(i))
	}
	if n := len(rl.buckets); n > rlMaxBuckets {
		t.Errorf("%d buckets, want at most %d", n, rlMaxBuckets)
	}
	// Idle long enough to be full again: they go first, the active one stays.
	for _, b := range rl.buckets {
		b.last = b.last.Add(-time.Minute)
	}
	for rl.allow("busy") {
	}
	for i := 0; i < rlMaxBuckets; i++ {
		rl.allow("new" + strconv.Itoa(i))
		if i == 10 && rl.allow("busy") {
			t.Error("a busy address got a new burst")
		}
	}
}
