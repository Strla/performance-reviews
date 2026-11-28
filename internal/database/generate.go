package database

// sqlc does not delete the code of removed queries, so each run starts from an empty db directory.
//go:generate rm -rf db
//go:generate go -C ../../tools tool sqlc generate -f ../internal/database/sqlc.yaml
