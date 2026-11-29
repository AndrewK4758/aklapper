package privacy

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestLoadAbortConfigFromEnvMergesBothDenylistsInAbortMode(t *testing.T) {
	t.Setenv("AI_PRIVACY_DENYLIST", "Confidential Alpha Corp")
	t.Setenv("AI_PRIVACY_DENYLIST_FILE", "")
	t.Setenv("DOSSIER_PRIVACY_DENYLIST", base64.StdEncoding.EncodeToString([]byte(`["Secret Beta Client"]`)))

	cfg, err := LoadAbortConfigFromEnv()
	if err != nil {
		t.Fatalf("LoadAbortConfigFromEnv failed: %v", err)
	}
	if cfg.DenylistAction != ActionAbort {
		t.Fatalf("expected DenylistAction=%q, got %q", ActionAbort, cfg.DenylistAction)
	}
	if cfg.SecretAction != ActionAbort {
		t.Fatalf("expected SecretAction=%q, got %q", ActionAbort, cfg.SecretAction)
	}

	cases := []struct {
		name  string
		input string
	}{
		{name: "ai denylist term", input: "We built platforms for Confidential Alpha Corp recently."},
		{name: "dossier denylist term", input: "Prior work included Secret Beta Client engagements."},
		{name: "built-in secret", input: "Use token ghp_1234567890abcdef1234567890abcdef123456 for access."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guard := NewStreamGuard(cfg, "corr-test")
			var emitted strings.Builder
			out1, err1 := guard.Process(tc.input)
			emitted.WriteString(out1)
			aborted := errors.Is(err1, ErrPrivacyAborted)
			if !aborted {
				out2, err2 := guard.Flush()
				emitted.WriteString(out2)
				aborted = errors.Is(err2, ErrPrivacyAborted)
			}
			if !aborted {
				t.Fatalf("expected fail-closed ErrPrivacyAborted for %q, emitted=%q", tc.name, emitted.String())
			}
			if strings.Contains(emitted.String(), "[REDACTED]") {
				t.Fatalf("abort mode must never emit [REDACTED], got %q", emitted.String())
			}
		})
	}
}

func TestLoadAbortConfigFromEnvAllowsCleanText(t *testing.T) {
	t.Setenv("AI_PRIVACY_DENYLIST", "Confidential Alpha Corp")
	t.Setenv("AI_PRIVACY_DENYLIST_FILE", "")
	t.Setenv("DOSSIER_PRIVACY_DENYLIST", "")

	cfg, err := LoadAbortConfigFromEnv()
	if err != nil {
		t.Fatalf("LoadAbortConfigFromEnv failed: %v", err)
	}
	guard := NewStreamGuard(cfg, "corr-clean")
	out1, err1 := guard.Process("Thanks for reaching out about Go backend engineering.")
	out2, err2 := guard.Flush()
	if err1 != nil || err2 != nil {
		t.Fatalf("unexpected error on clean text: err1=%v err2=%v", err1, err2)
	}
	out := out1 + out2
	if out != "Thanks for reaching out about Go backend engineering." {
		t.Fatalf("unexpected output: %q", out)
	}
}
