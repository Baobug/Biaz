package scheduler

import (
	"context"
	"testing"
	"time"
)

func TestWriterWaitsAndCancelledWaiterReleasesAdmission(t *testing.T) {
	r := NewResources()
	releaseRead, err := r.Acquire(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err = r.Acquire(ctx, false); err == nil {
		t.Fatal("write overlapped active reader")
	}
	releaseSecond, err := r.Acquire(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	releaseSecond()
	releaseRead()
	releaseWrite, err := r.Acquire(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	if _, err = r.Acquire(ctx2, true); err == nil {
		t.Fatal("read overlapped writer")
	}
	releaseWrite()
}
