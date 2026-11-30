package main

import (
	"os"
	"testing"
)

func TestLogOutput(t *testing.T) {
	for _, test := range []struct {
		args []string
		want *os.File
	}{
		{args: []string{"serve"}, want: os.Stdout},
		{args: []string{"migrate"}, want: os.Stderr},
		{args: []string{"admin", "setup-link"}, want: os.Stderr},
		{args: nil, want: os.Stderr},
	} {
		if got := logOutput(test.args); got != test.want {
			t.Errorf("logOutput(%q) = %s, want %s", test.args, got.Name(), test.want.Name())
		}
	}
}

func TestLocalAddress(t *testing.T) {
	for listen, want := range map[string]string{
		":8080":          "localhost:8080",
		"0.0.0.0:8080":   "localhost:8080",
		"[::]:8080":      "localhost:8080",
		"127.0.0.1:8080": "127.0.0.1:8080",
		"localhost":      "localhost",
	} {
		if got := localAddress(listen); got != want {
			t.Errorf("localAddress(%q) = %q, want %q", listen, got, want)
		}
	}
}
