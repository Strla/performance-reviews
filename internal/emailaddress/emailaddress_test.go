package emailaddress

import (
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		typed string
		want  string
	}{
		{"plain", "ana@example.com", "ana@example.com"},
		{"surrounding spaces", "  ana@example.com\t", "ana@example.com"},
		{"local part keeps its case", "Ana@Example.COM", "Ana@example.com"},
		{"Unicode domain", "ana@bücher.de", "ana@bücher.de"},
		{"Unicode domain in capitals", "ana@BÜCHER.DE", "ana@bücher.de"},
		{"domain as Chromium sends it", "ana@xn--bcher-kva.de", "ana@bücher.de"},
		{"decomposed letters", "z\u030celjko@example.hr", "željko@example.hr"},
		{"decomposed letters in the domain", "ana@be\u0308cher.de", "ana@bëcher.de"},
		{"Croatian domain", "ana@čokolada.hr", "ana@čokolada.hr"},
		{"single-label domain", "ana@localhost", "ana@localhost"},
		{"German sharp s stays", "ana@straße.de", "ana@straße.de"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, ok := Normalize(test.typed)
			if !ok || got != test.want {
				t.Errorf("Normalize(%q) = %q, %t; want %q, true", test.typed, got, ok, test.want)
			}
		})
	}
}

func TestNormalizeRefuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		typed string
	}{
		{"empty", ""},
		{"no at sign", "ana.example.com"},
		{"no domain", "ana@"},
		{"no local part", "@example.com"},
		{"display name", "Ana <ana@example.com>"},
		{"comment", "ana@example.com (Ana)"},
		{"two addresses", "ana@example.com, bo@example.com"},
		{"line break", "ana@example.com\nBcc: bo@example.com"},
		{"NUL", "ana\x00@example.com"},
		{"bidirectional override", "ana\u202e@example.com"},
		{"domain with a space", "ana@exa mple.com"},
		{"domain with an underscore", "ana@exa_mple.com"},
		{"broken punycode", "ana@xn--a.de"},
		{"too long", strings.Repeat("a", 64) + "@" + strings.Repeat("b", 186) + ".com"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if got, ok := Normalize(test.typed); ok {
				t.Errorf("Normalize(%q) = %q, true; want false", test.typed, got)
			}
		})
	}
}
