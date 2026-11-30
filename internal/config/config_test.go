package config

import (
	"strings"
	"testing"
)

func TestParseAppURL(t *testing.T) {
	tests := []struct {
		raw     string
		want    string
		wantErr string
	}{
		{raw: "https://reviews.example.com", want: "https://reviews.example.com"},
		{raw: "https://reviews.example.com/", want: "https://reviews.example.com"},
		{raw: "https://reviews.example.com:8443", want: "https://reviews.example.com:8443"},
		{raw: "http://localhost:8080", want: "http://localhost:8080"},
		{raw: "http://reviews.localhost", want: "http://reviews.localhost"},
		{raw: "https://Reviews.Example.COM", want: "https://reviews.example.com"},
		{raw: "https://reviews.example.com:443", want: "https://reviews.example.com"},
		{raw: "https://reviews.example.com:", want: "https://reviews.example.com"},
		{raw: "http://localhost:80", want: "http://localhost"},
		{raw: "https://reviews.example.com.", wantErr: "must not end its host name with a dot"},
		{raw: "http://LOCALHOST:8080", want: "http://localhost:8080"},
		{raw: "", wantErr: "not set"},
		{raw: "http://reviews.example.com", wantErr: "must use https"},
		{raw: "http://127.0.0.1:8080", wantErr: "not an IP address"},
		{raw: "http://[::1]:8080", wantErr: "not an IP address"},
		{raw: "https://192.168.1.10", wantErr: "not an IP address"},
		{raw: "localhost:8080", wantErr: "must start with https://"},
		{raw: "ftp://reviews.example.com", wantErr: "must start with https://"},
		{raw: "https://", wantErr: "must start with https://"},
		{raw: "https://reviews.example.com/app", wantErr: "under a path"},
		{raw: "https://reviews.example.com/?x=1", wantErr: "only a scheme and a host"},
		{raw: "https://admin@reviews.example.com", wantErr: "only a scheme and a host"},
	}

	for _, test := range tests {
		t.Run(test.raw, func(t *testing.T) {
			got, err := ParseAppURL(test.raw)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.String() != test.want {
				t.Errorf("ParseAppURL = %q, want %q", got, test.want)
			}
		})
	}
}
