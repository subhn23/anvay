package ctxbudget

import (
	"fmt"
	"regexp"
	"strings"
)

var ansiRegex = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

// EstimateTokens gives a fast deterministic token estimate (~4 chars/token).
func EstimateTokens(s string) int {
	if len(s) == 0 {
		return 0
	}
	return (len(s) + 3) / 4
}

// StripANSI removes terminal escape sequences and normalizes carriage-return spinners.
func StripANSI(s string) string {
	cleaned := ansiRegex.ReplaceAllString(s, "")
	lines := strings.Split(cleaned, "\n")
	for i, line := range lines {
		if idx := strings.LastIndex(line, "\r"); idx >= 0 {
			lines[i] = line[idx+1:]
		}
	}
	return strings.Join(lines, "\n")
}

// CompressOutput deterministically reduces noisy build/test tool output with zero LLM calls:
// 1. Strips ANSI/spinner codes
// 2. Deduplicates repeated consecutive lines
// 3. Keeps diagnostic/error lines + head/tail within maxTokens
func CompressOutput(raw string, maxTokens int) (string, int) {
	origTokens := EstimateTokens(raw)
	if maxTokens <= 0 {
		maxTokens = 2500
	}
	cleaned := StripANSI(raw)
	deduped := dedupeConsecutive(cleaned)
	if EstimateTokens(deduped) <= maxTokens {
		saved := origTokens - EstimateTokens(deduped)
		if saved < 0 {
			saved = 0
		}
		return deduped, saved
	}

	maxChars := maxTokens * 4
	lines := strings.Split(deduped, "\n")

	var priority []string
	var other []string
	for _, line := range lines {
		if isHighSignalLine(line) {
			priority = append(priority, line)
		} else {
			other = append(other, line)
		}
	}

	var b strings.Builder
	// Keep first 15 lines for command/context header.
	headEnd := 15
	if headEnd > len(lines) {
		headEnd = len(lines)
	}
	for _, l := range lines[:headEnd] {
		b.WriteString(l)
		b.WriteByte('\n')
	}

	// Keep high-signal error/diagnostic lines up to 60% of remaining budget.
	if len(priority) > 0 {
		b.WriteString("... [compressed middle; key diagnostics] ...\n")
		for _, l := range priority {
			if b.Len()+len(l)+200 > maxChars {
				break
			}
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}

	// Keep tail summary if space remains.
	tailStart := len(lines) - 20
	if tailStart < headEnd {
		tailStart = headEnd
	}
	if tailStart < len(lines) && b.Len() < maxChars {
		b.WriteString("... [tail] ...\n")
		for _, l := range lines[tailStart:] {
			if b.Len()+len(l)+32 > maxChars {
				break
			}
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}

	out := strings.TrimSpace(b.String())
	if len(out) > maxChars {
		out = out[:maxChars] + "\n... [truncated to context budget]"
	}
	saved := origTokens - EstimateTokens(out)
	if saved < 0 {
		saved = 0
	}
	return out, saved
}

func dedupeConsecutive(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	var prev string
	count := 0
	flush := func() {
		if count == 0 {
			return
		}
		out = append(out, prev)
		if count > 1 {
			out = append(out, fmt.Sprintf("  ... [repeated %d more times]", count-1))
		}
	}
	for _, l := range lines {
		trimmed := strings.TrimRight(l, " \t")
		if trimmed == prev {
			count++
			continue
		}
		flush()
		prev = trimmed
		count = 1
	}
	flush()
	return strings.Join(out, "\n")
}

func isHighSignalLine(line string) bool {
	low := strings.ToLower(line)
	for _, kw := range []string{"error", "fail", "panic", "exception", "assert", "expected", "received", "not ok", "✖", "✗", "undefined", "cannot find", "warning:"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}
