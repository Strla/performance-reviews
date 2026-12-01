package database

import (
	"context"
	"encoding/hex"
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

// AsSession runs fn in one transaction as the person signed in with the session whose token hash is given.
// The database resolves the person from the session itself, for current_person_id() and row-level security,
// so a request can act only as the person whose cookie it holds; with an ended session it acts as no one.
// Pass pgx.ReadOnly when fn only reads.
func (s *Store) AsSession(ctx context.Context, sessionHash []byte, access pgx.TxAccessMode, fn func(*db.Queries) error) error {
	if len(sessionHash) == 0 {
		return errors.New("AsSession needs a session")
	}

	return s.inTransaction(ctx, hex.EncodeToString(sessionHash), access, func(tx pgx.Tx) error {
		return fn(s.queries.WithTx(tx))
	})
}

// AsSessionTx is AsSession for steps that also need the transaction itself, such as adding a job in it.
func (s *Store) AsSessionTx(ctx context.Context, sessionHash []byte, access pgx.TxAccessMode, fn func(*db.Queries, pgx.Tx) error) error {
	if len(sessionHash) == 0 {
		return errors.New("AsSessionTx needs a session")
	}

	return s.inTransaction(ctx, hex.EncodeToString(sessionHash), access, func(tx pgx.Tx) error {
		return fn(s.queries.WithTx(tx), tx)
	})
}

// Anonymous runs fn in one transaction with no session, for steps such as signing in that happen before
// anyone is known. Row-level security policies then see no current person.
func (s *Store) Anonymous(ctx context.Context, access pgx.TxAccessMode, fn func(*db.Queries) error) error {
	return s.inTransaction(ctx, "", access, func(tx pgx.Tx) error {
		return fn(s.queries.WithTx(tx))
	})
}

// AnonymousTx runs fn like Anonymous, and gives it the transaction as well, so it can add a background job that
// exists only if the transaction commits.
func (s *Store) AnonymousTx(ctx context.Context, access pgx.TxAccessMode, fn func(*db.Queries, pgx.Tx) error) error {
	return s.inTransaction(ctx, "", access, func(tx pgx.Tx) error {
		return fn(s.queries.WithTx(tx), tx)
	})
}

// inTransaction sets the session, or clears it when sessionHash is "", only for this transaction, so it never
// leaks to the next request that borrows the same pooled connection.
func (s *Store) inTransaction(ctx context.Context, sessionHash string, access pgx.TxAccessMode, fn func(pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: access}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.session_token_hash', $1, true)", sessionHash); err != nil {
			return fmt.Errorf("set the session: %w", err)
		}

		return fn(tx)
	})
}

// TouchSession checks the session with tokenHash, keeps it alive, and returns its person, or pgx.ErrNoRows when it
// has ended. touch_session needs no setting local to a transaction, so it runs as a statement of its own: one
// round trip instead of a transaction's four.
func (s *Store) TouchSession(ctx context.Context, tokenHash []byte) (uuid.UUID, error) {
	return s.queries.TouchSession(ctx, tokenHash)
}
