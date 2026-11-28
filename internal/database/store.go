package database

import (
	"context"
	"errors"
	"fmt"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strla/performance-reviews/internal/database/db"
)

// Store runs queries as the app_api role, one transaction per call.
type Store struct {
	pool    *pgxpool.Pool
	queries *db.Queries
}

// NewStore returns a Store that runs its transactions on pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, queries: db.New(pool)}
}

// AsPerson runs fn in one transaction in which row-level security sees personID as the current person.
// Pass pgx.ReadOnly when fn only reads.
func (s *Store) AsPerson(ctx context.Context, personID uuid.UUID, access pgx.TxAccessMode, fn func(*db.Queries) error) error {
	if personID == uuid.Nil() {
		return errors.New("AsPerson needs a person")
	}

	return s.inTransaction(ctx, &personID, access, func(tx pgx.Tx) error {
		return fn(s.queries.WithTx(tx))
	})
}

// Anonymous runs fn in one transaction with no current person, for steps such as sign-in and setup
// that happen before anyone is known. Row-level security policies then see no current person.
func (s *Store) Anonymous(ctx context.Context, access pgx.TxAccessMode, fn func(*db.Queries) error) error {
	return s.inTransaction(ctx, nil, access, func(tx pgx.Tx) error {
		return fn(s.queries.WithTx(tx))
	})
}

// inTransaction sets the current person, or clears it when personID is nil, only for this transaction,
// so it never leaks to the next request that borrows the same pooled connection.
func (s *Store) inTransaction(ctx context.Context, personID *uuid.UUID, access pgx.TxAccessMode, fn func(pgx.Tx) error) error {
	current := ""
	if personID != nil {
		current = personID.String()
	}

	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: access}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.user_id', $1, true)", current); err != nil {
			return fmt.Errorf("set the current person: %w", err)
		}

		return fn(tx)
	})
}
