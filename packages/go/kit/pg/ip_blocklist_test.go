package pg

import (
	"errors"
	"testing"
)

func TestNormalizeCIDRInput(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "80.94.95.173", want: "80.94.95.173/32"},
		{in: "80.94.95.173/24", want: "80.94.95.0/24"},
		{in: " 80.94.95.0/24 ", want: "80.94.95.0/24"},
		{in: "2a02:c207:2325:5043::1", want: "2a02:c207:2325:5043::1/128"},
		{in: "2a02:c207:2325:5043::1/64", want: "2a02:c207:2325:5043::/64"},
		{in: "", wantErr: true},
		{in: "not-an-ip", wantErr: true},
		{in: "80.94.95.0/99", wantErr: true},
	}

	for _, tc := range cases {
		got, err := NormalizeCIDRInput(tc.in)
		if tc.wantErr {
			if !errors.Is(err, ErrInvalidCIDR) {
				t.Fatalf("NormalizeCIDRInput(%q): expected ErrInvalidCIDR, got %v", tc.in, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("NormalizeCIDRInput(%q): unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("NormalizeCIDRInput(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
