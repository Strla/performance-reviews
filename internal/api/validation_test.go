package api

import (
	"strings"
	"testing"
)

func TestValidateSetup(t *testing.T) {
	valid := Setup{Token: "abc", OrganizationName: "Example", Name: "Ana", Email: "ana@example.com"}

	tests := []struct {
		name    string
		change  func(*Setup)
		want    Setup
		wantErr string
	}{
		{name: "valid", change: func(*Setup) {}, want: valid},
		{
			name: "surrounding spaces are trimmed",
			change: func(s *Setup) {
				s.OrganizationName, s.Name, s.Email = " Example\t", "\nAna ", " ana@example.com "
			},
			want: valid,
		},
		{name: "a name of 200 characters", change: func(s *Setup) { s.Name = strings.Repeat("ž", 200) }, want: Setup{Token: "abc", OrganizationName: "Example", Name: strings.Repeat("ž", 200), Email: "ana@example.com"}},
		{name: "no token", change: func(s *Setup) { s.Token = "" }, wantErr: "token"},
		{name: "a token that is too long", change: func(s *Setup) { s.Token = strings.Repeat("a", 65) }, wantErr: "token"},
		{name: "only spaces for the organization", change: func(s *Setup) { s.OrganizationName = "  " }, wantErr: "organization"},
		{name: "a name of 201 characters", change: func(s *Setup) { s.Name = strings.Repeat("ž", 201) }, wantErr: "Your name"},
		{name: "a NUL in the organization's name", change: func(s *Setup) { s.OrganizationName = "Ex\x00ample" }, wantErr: "organization's name contains"},
		{name: "a line break inside the name", change: func(s *Setup) { s.Name = "Ana\nKovač" }, wantErr: "Your name contains"},
		{name: "a right-to-left override in the name", change: func(s *Setup) { s.Name = "Ana\u202eKovač" }, wantErr: "Your name contains"},
		{name: "a right-to-left mark in the email", change: func(s *Setup) { s.Email = "ana@example.com\u200f" }, wantErr: "email address"},
		{name: "letters and marks of other scripts", change: func(s *Setup) { s.Name = "Željko Šimić محمد" }, want: Setup{Token: "abc", OrganizationName: "Example", Name: "Željko Šimić محمد", Email: "ana@example.com"}},
		{
			name:   "an international domain as Chromium sends it",
			change: func(s *Setup) { s.Email = "ana@xn--bcher-kva.de" },
			want:   Setup{Token: "abc", OrganizationName: "Example", Name: "Ana", Email: "ana@bücher.de"},
		},
		{
			name:   "a domain in capitals",
			change: func(s *Setup) { s.Email = "Ana@BÜCHER.de" },
			want:   Setup{Token: "abc", OrganizationName: "Example", Name: "Ana", Email: "Ana@bücher.de"},
		},
		{name: "no email", change: func(s *Setup) { s.Email = "" }, wantErr: "email address"},
		{name: "an email without a domain", change: func(s *Setup) { s.Email = "ana@" }, wantErr: "email address"},
		{name: "an email with a display name", change: func(s *Setup) { s.Email = "Ana <ana@example.com>" }, wantErr: "email address"},
		{name: "two emails", change: func(s *Setup) { s.Email = "ana@example.com, bo@example.com" }, wantErr: "email address"},
		{name: "an email that is too long", change: func(s *Setup) { s.Email = strings.Repeat("a", 243) + "@example.com" }, wantErr: "email address"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := valid
			test.change(&body)

			got, problem := validateSetup(&body)
			if test.wantErr != "" {
				if !strings.Contains(problem, test.wantErr) {
					t.Fatalf("problem = %q, want it to mention %q", problem, test.wantErr)
				}
				return
			}
			if problem != "" || got != test.want {
				t.Errorf("validateSetup = %+v, %q; want %+v", got, problem, test.want)
			}
		})
	}

	if _, problem := validateSetup(nil); problem == "" {
		t.Error("validateSetup accepted a missing body")
	}
}

func TestNormalizeCode(t *testing.T) {
	tests := []struct {
		typed string
		want  string
		ok    bool
	}{
		{typed: "482913", want: "482913", ok: true},
		{typed: " 482 913 ", want: "482913", ok: true},
		{typed: "482-913", want: "482913", ok: true},
		{typed: "482\u2013913", want: "482913", ok: true},
		{typed: "48291", ok: false},
		{typed: "4829134", ok: false},
		{typed: "48291a", ok: false},
		{typed: "", ok: false},
		{typed: "\uff14\uff18\uff12\uff19\uff11\uff13", ok: false},
	}

	for _, test := range tests {
		got, ok := normalizeCode(test.typed)
		if ok != test.ok || (ok && got != test.want) {
			t.Errorf("normalizeCode(%q) = %q, %v; want %q, %v", test.typed, got, ok, test.want, test.ok)
		}
	}
}
