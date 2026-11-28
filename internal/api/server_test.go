package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/strla/performance-reviews/internal/auth"
)

type fakeDatabase struct {
	err error
}

func (f fakeDatabase) Ping(context.Context) error {
	return f.err
}

func TestGetHealthLogsWhyTheDatabaseIsUnreachable(t *testing.T) {
	var logs bytes.Buffer
	server := NewServer(fakeDatabase{err: errors.New("connection refused")}, nil, auth.Cookies{}, slog.New(slog.NewTextHandler(&logs, nil)))

	response, err := server.GetHealth(t.Context(), GetHealthRequestObject{})
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := response.(GetHealth503JSONResponse); !ok {
		t.Fatalf("response = %T, want GetHealth503JSONResponse", response)
	}

	if logged := logs.String(); !strings.Contains(logged, "database ping failed") || !strings.Contains(logged, "connection refused") {
		t.Errorf("log = %q, want the ping error", logged)
	}
}
