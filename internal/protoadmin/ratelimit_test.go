package protoadmin

import (
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
)

// A principal gets 100 requests per second over a minute by default
// (REQ-ADM-50).
func TestRateLimiter_DefaultAndWindow(t *testing.T) {
	clk := clock.NewFake(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	rl := newRateLimiter(clk, defaultRequestsPerMinute, time.Minute)
	for i := 0; i < 6000; i++ {
		if ok, _ := rl.allow("principal:1"); !ok {
			t.Fatalf("request %d refused", i+1)
		}
		if i == 2999 {
			clk.Advance(20 * time.Second)
		}
	}
	ok, retry := rl.allow("principal:1")
	if ok || retry != 40*time.Second {
		t.Fatalf("request 6001: ok=%v retry=%v, want a refusal for 40s", ok, retry)
	}
	if ok, _ := rl.allow("principal:2"); !ok {
		t.Fatal("another principal is refused")
	}
	clk.Advance(40*time.Second + time.Millisecond)
	for i := 0; i < 3000; i++ {
		if ok, _ := rl.allow("principal:1"); !ok {
			t.Fatalf("request %d after the window refused", i+1)
		}
	}
	if ok, _ := rl.allow("principal:1"); ok {
		t.Fatal("the second half of the window does not count")
	}
}
