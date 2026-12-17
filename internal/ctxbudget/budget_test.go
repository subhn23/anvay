package ctxbudget

import (
	"fmt"
	"strings"
	"testing"
)

func TestCompressOutputStripsANSIAndDedupesAndKeepsErrors(t *testing.T) {
	var b strings.Builder
	b.WriteString("\x1b[31mRunning suite...\x1b[0m\n")
	for i := 0; i < 40; i++ {
		b.WriteString("ok step\n")
	}
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&b, "noise line %d padding payload for large log test\n", i)
	}
	b.WriteString("FAIL: AssertionError expected 2 received 3 at src/core/compile.ts:42\n")
	b.WriteString("Tests: 1 failed, 10 passed\n")

	compressed, saved := CompressOutput(b.String(), 300)
	if saved <= 0 {
		t.Fatalf("expected positive token savings, got %d", saved)
	}
	if strings.Contains(compressed, "\x1b[31m") {
		t.Fatalf("expected ANSI codes stripped")
	}
	if !strings.Contains(compressed, "repeated 39 more times") {
		t.Fatalf("expected consecutive repeats deduplicated, got:\n%s", compressed)
	}
	if !strings.Contains(compressed, "AssertionError expected 2 received 3") {
		t.Fatalf("expected error line preserved, got:\n%s", compressed)
	}
	if EstimateTokens(compressed) > 340 {
		t.Fatalf("compressed output exceeded budget: %d tokens", EstimateTokens(compressed))
	}
}
