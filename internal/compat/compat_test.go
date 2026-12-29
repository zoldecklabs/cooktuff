package compat_test

import (
	"net/url"
	"slices"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/compat"
	"github.com/zoldecklabs/cooktuff/internal/config"
)

func TestMatrixIsWellFormed(t *testing.T) {
	known := []string{config.HarnessClaudeCode, config.HarnessCodex}
	matrix := compat.Matrix()

	var ids []string
	for _, h := range matrix {
		ids = append(ids, h.ID)
		if !slices.Contains(known, h.ID) {
			t.Errorf("harness %q is not a harness the config supports", h.ID)
		}
		if len(h.Features) == 0 {
			t.Errorf("%s: no features", h.ID)
		}
		seen := map[string]bool{}
		for _, f := range h.Features {
			name := h.ID + "/" + f.ID
			if f.ID == "" || seen[f.ID] {
				t.Errorf("%s: feature id is empty or repeated", name)
			}
			seen[f.ID] = true
			if f.Description == "" {
				t.Errorf("%s: no description", name)
			}
			if u, err := url.Parse(f.Source); err != nil || u.Scheme != "https" || u.Host == "" {
				t.Errorf("%s: source %q is not an https URL", name, f.Source)
			}
			if f.Unverified != (f.MinVersion == "") {
				t.Errorf("%s: unverified = %t with minimum version %q; exactly the unverified entries have no version", name, f.Unverified, f.MinVersion)
			}
			if f.MinVersion == "" {
				continue
			}
			if v, ok := compat.ParseVersion(f.MinVersion); !ok || v.String() != f.MinVersion {
				t.Errorf("%s: minimum version %q is not a plain x.y.z version", name, f.MinVersion)
			}
		}
	}
	slices.Sort(ids)
	if !slices.Equal(ids, known) {
		t.Errorf("harnesses = %v, want each of %v once", ids, known)
	}
}

func TestFeatures(t *testing.T) {
	for _, h := range compat.Matrix() {
		if got := compat.Features(h.ID); len(got) != len(h.Features) {
			t.Errorf("Features(%q) has %d features, want %d", h.ID, len(got), len(h.Features))
		}
	}
	if got := compat.Features("unknown"); len(got) != 0 {
		t.Errorf("Features(unknown) = %v, want none", got)
	}
}

func TestParseVersion(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		want   string
		wantOK bool
	}{
		{name: "claude code", raw: "2.1.358 (Claude Code)", want: "2.1.358", wantOK: true},
		{name: "codex", raw: "codex-cli 0.149.1", want: "0.149.1", wantOK: true},
		{name: "plain", raw: "1.2.3", want: "1.2.3", wantOK: true},
		{name: "v prefix and pre-release", raw: "tool v10.20.30-beta.1", want: "10.20.30", wantOK: true},
		{name: "surrounding space", raw: "  0.94.0\n", want: "0.94.0", wantOK: true},
		{name: "two parts", raw: "codex-cli 0.149", want: "0.0.0"},
		{name: "no digits", raw: "unknown", want: "0.0.0"},
		{name: "empty", raw: "", want: "0.0.0"},
		{name: "number too large", raw: "1.2.99999999999999999999", want: "0.0.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := compat.ParseVersion(tt.raw)
			if ok != tt.wantOK || got.String() != tt.want {
				t.Errorf("ParseVersion(%q) = %s, %t; want %s, %t", tt.raw, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestVersionLess(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"2.1.276", "2.1.277", true},
		{"2.1.277", "2.1.277", false},
		{"2.1.278", "2.1.277", false},
		{"2.0.999", "2.1.0", true},
		{"1.9.9", "2.0.0", true},
		{"0.149.1", "0.94.0", false},
		{"3.0.0", "2.9.9", false},
	}
	for _, tt := range tests {
		a, _ := compat.ParseVersion(tt.a)
		b, _ := compat.ParseVersion(tt.b)
		if got := a.Less(b); got != tt.want {
			t.Errorf("%s less than %s = %t, want %t", tt.a, tt.b, got, tt.want)
		}
	}
}
