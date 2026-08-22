package service_test

import (
	"testing"
	"time"

	"github.com/kerhoff/healthbot/internal/service"
)

func TestRateLimiterBurstThenRefill(t *testing.T) {
	now := testNow
	clock := func() time.Time { return now }
	// 60 per hour is one per minute, with a burst of three.
	limiter := service.NewRateLimiter(60, 3, clock)

	for i := 0; i < 3; i++ {
		if ok, _ := limiter.Allow(1); !ok {
			t.Fatalf("call %d was refused inside the burst allowance", i+1)
		}
	}

	ok, wait := limiter.Allow(1)
	if ok {
		t.Fatal("the fourth call should have been refused")
	}
	if wait <= 0 || wait > time.Minute+time.Second {
		t.Errorf("wait = %v, want about a minute", wait)
	}

	// One minute later exactly one token is back.
	now = now.Add(time.Minute)
	if ok, _ := limiter.Allow(1); !ok {
		t.Error("a token should have been replenished after a minute")
	}
	if ok, _ := limiter.Allow(1); ok {
		t.Error("only one token should have been replenished")
	}
}

func TestRateLimiterIsPerUser(t *testing.T) {
	limiter := service.NewRateLimiter(60, 1, clockAt(testNow))

	if ok, _ := limiter.Allow(1); !ok {
		t.Fatal("the first user's call was refused")
	}
	if ok, _ := limiter.Allow(1); ok {
		t.Fatal("the first user should now be limited")
	}
	if ok, _ := limiter.Allow(2); !ok {
		t.Error("a second user must have their own allowance")
	}
}

func TestRateLimiterDoesNotAccumulateBeyondTheBurst(t *testing.T) {
	now := testNow
	limiter := service.NewRateLimiter(60, 2, func() time.Time { return now })

	// Idle for an hour: the bucket must cap at the burst size, not at 60.
	now = now.Add(time.Hour)
	for i := 0; i < 2; i++ {
		if ok, _ := limiter.Allow(1); !ok {
			t.Fatalf("call %d was refused", i+1)
		}
	}
	if ok, _ := limiter.Allow(1); ok {
		t.Error("the bucket accumulated beyond the burst size")
	}
}
