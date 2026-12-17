package lock

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestFileLockAcquireInspectRelease(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ollama.lock")
	l1 := New(p)

	if err := l1.Acquire(context.Background(), Holder{Project: "visilearn", TaskID: "T-001", Stage: "red", Model: "mimo-v2.6:9b"}); err != nil {
		t.Fatalf("Acquire l1: %v", err)
	}

	held, holder := Inspect(p)
	if !held || holder == nil || holder.Model != "mimo-v2.6:9b" {
		t.Fatalf("expected held lock with metadata, got held=%v holder=%+v", held, holder)
	}

	// Second handle with short timeout must fail while l1 holds lock.
	l2 := New(p)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := l2.Acquire(ctx, Holder{Project: "other"}); err == nil {
		t.Fatalf("expected l2 Acquire to block/timeout while l1 holds lock")
	}

	if err := l1.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	held, _ = Inspect(p)
	if held {
		t.Fatalf("expected lock free after Release")
	}
}
