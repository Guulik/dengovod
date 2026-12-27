package integration

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
)

func TestQuotaConcurrentBoundaryAndReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var limits requestLimits
		var allowed atomic.Int32
		var workers sync.WaitGroup
		id := uuid.New()
		for range 100 {
			workers.Go(func() {
				if limits.allow(id) {
					allowed.Add(1)
				}
			})
		}
		workers.Wait()
		if allowed.Load() != 60 {
			t.Fatalf("admitted %d concurrent requests", allowed.Load())
		}
		for range 30 {
			if !limits.allow(uuid.Nil) {
				t.Fatal("anonymous quota exhausted early")
			}
		}
		time.Sleep(time.Minute - time.Nanosecond)
		if limits.allow(id) || limits.allow(uuid.Nil) {
			t.Fatal("quota reset early")
		}
		time.Sleep(time.Nanosecond)
		if !limits.allow(id) || !limits.allow(uuid.Nil) {
			t.Fatal("quota did not reset after one minute")
		}
	})
}

func TestBoundedQuotaStorage(t *testing.T) {
	var limits requestLimits
	first := uuid.New()
	if !limits.allow(first) {
		t.Fatal("first ID rejected")
	}
	for range 1023 {
		if !limits.allow(uuid.New()) {
			t.Fatal("valid key rejected before capacity")
		}
	}
	if limits.allow(uuid.New()) || !limits.allow(first) || !limits.allow(uuid.Nil) {
		t.Fatal("unexpected capacity or quota eviction")
	}
}
