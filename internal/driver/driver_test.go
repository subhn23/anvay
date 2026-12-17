package driver

import (
	"strings"
	"testing"
)

func TestResolveDriversAndOllamaFlags(t *testing.T) {
	cases := []struct {
		name       string
		model      string
		usesOllama bool
	}{
		{"pi", "mimo-v2.6:9b", true},
		{"pi", "anthropic/claude-sonnet", false},
		{"omp", "gemma4:12b-mlx", true},
		{"opencode", "ollama/mimo-v2.6:9b", true},
		{"opencode", "openai/gpt-4o", false},
		{"claude", "sonnet", false},
		{"agy", "", false},
	}
	for _, tc := range cases {
		drv, err := Resolve(tc.name)
		if err != nil {
			t.Fatalf("Resolve(%s): %v", tc.name, err)
		}
		if drv.UsesLocalOllamaFor(tc.model) != tc.usesOllama {
			t.Fatalf("%s(%s) UsesLocalOllamaFor=%v, want %v", tc.name, tc.model, drv.UsesLocalOllamaFor(tc.model), tc.usesOllama)
		}
	}
	if _, err := Resolve("unknown"); err == nil {
		t.Fatalf("expected error for unknown driver")
	}
}

func TestExtractOpenCodeJSONL(t *testing.T) {
	raw := "{\"type\":\"step_start\"}\n{\"type\":\"text\",\"part\":{\"text\":\"hello \"}}\n{\"type\":\"text\",\"part\":{\"text\":\"world\"}}\n"
	if got := extractOpenCodeJSONL(raw); got != "hello world" {
		t.Fatalf("got %q", got)
	}
}

func TestExtractJSONText(t *testing.T) {
	if got := extractJSONText(`{"result":"hello world"}`); got != "hello world" {
		t.Fatalf("got %q", got)
	}
	if got := extractJSONText(`{"response":"ok"}`); got != "ok" {
		t.Fatalf("got %q", got)
	}
	if got := extractJSONText("plain text"); got != "plain text" {
		t.Fatalf("got %q", got)
	}
}

func TestBuildChildEnvIncludesLocalBin(t *testing.T) {
	env := BuildChildEnv(map[string]string{"FOO": "bar"})
	foundPath := false
	foundFoo := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") && strings.Contains(kv, ".local/bin") {
			foundPath = true
		}
		if kv == "FOO=bar" {
			foundFoo = true
		}
	}
	if !foundPath || !foundFoo {
		t.Fatalf("missing expected env entries: path=%v foo=%v", foundPath, foundFoo)
	}
}
