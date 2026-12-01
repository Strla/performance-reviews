package httpserver

import (
	"testing"

	"github.com/strla/performance-reviews/internal/database/databasetest"
)

// TestMain removes the Postgres server the package's tests share once they are done.
func TestMain(m *testing.M) {
	m.Run()
	databasetest.Stop()
}
