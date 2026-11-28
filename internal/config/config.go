// Package config reads the app's settings from environment variables.
package config

import "os"

// Config holds the settings every command needs.
type Config struct {
	ListenAddr string
	// DatabaseURL connects as the app_api role, which serves requests.
	DatabaseURL string
	// DatabaseOwnerURL connects as the app_owner role, which owns the tables and runs migrations.
	DatabaseOwnerURL string
}

// Load reads the configuration from the environment, filling in defaults.
func Load() Config {
	return Config{
		ListenAddr:       getenv("APP_LISTEN_ADDR", ":8080"),
		DatabaseURL:      os.Getenv("DATABASE_URL"),
		DatabaseOwnerURL: os.Getenv("DATABASE_OWNER_URL"),
	}
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}

	return fallback
}
