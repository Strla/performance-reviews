package api

import (
	"context"
	"time"
)

const databasePingTimeout = 2 * time.Second

// Pinger reports whether the database answers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Server implements the operations defined in api/openapi.yaml.
type Server struct {
	db Pinger
}

var _ StrictServerInterface = (*Server)(nil)

// NewServer returns a Server that checks the given database.
func NewServer(db Pinger) *Server {
	return &Server{db: db}
}

// GetHealth reports the server as healthy only when the database answers in time.
func (s *Server) GetHealth(ctx context.Context, _ GetHealthRequestObject) (GetHealthResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, databasePingTimeout)
	defer cancel()

	if err := s.db.Ping(ctx); err != nil {
		return GetHealth503JSONResponse{Status: HealthStatusUnavailable, Database: HealthDatabaseUnreachable}, nil
	}

	return GetHealth200JSONResponse{Status: HealthStatusOk, Database: HealthDatabaseOk}, nil
}
