package pg

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func strPtrForAnalyticsTest(s string) *string {
	return &s
}

func TestCleanNullableStrSanitizesUTF8AndNul(t *testing.T) {
	if got := cleanNullableStr(nil); got != nil {
		t.Fatalf("cleanNullableStr(nil) = %q, want nil", *got)
	}

	for _, tc := range []struct {
		name     string
		input    string
		wantNil  bool
		wantText string
	}{
		{
			name:    "whitespace and NUL only",
			input:   "  \x00 \t ",
			wantNil: true,
		},
		{
			name:    "invalid UTF-8 and NUL only",
			input:   "\xe9\x00\xc3",
			wantNil: true,
		},
		{
			name:     "mixed invalid UTF-8 and ASCII",
			input:    "caf\xe9.example",
			wantText: "caf.example",
		},
		{
			name:     "mixed NUL and truncated UTF-8 sequence",
			input:    "  bad\x00host\xc3(  ",
			wantText: "badhost(",
		},
		{
			name:     "valid UTF-8 trimmed",
			input:    "  café.example  ",
			wantText: "café.example",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := cleanNullableStr(strPtrForAnalyticsTest(tc.input))
			if tc.wantNil {
				if got != nil {
					t.Fatalf("cleanNullableStr(%q) = %q, want nil", tc.input, *got)
				}
				return
			}
			if got == nil {
				t.Fatalf("cleanNullableStr(%q) = nil, want %q", tc.input, tc.wantText)
			}
			if !utf8.ValidString(*got) || strings.ContainsRune(*got, 0) || *got != tc.wantText {
				t.Fatalf("cleanNullableStr(%q) = %q (valid=%v), want %q", tc.input, *got, utf8.ValidString(*got), tc.wantText)
			}
		})
	}
}
