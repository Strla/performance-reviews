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
