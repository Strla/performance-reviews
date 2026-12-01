package database

import (
	"testing"
	"time"

	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// River is still at version 0, so a minor update can bring a migration of its own. Fresh databases would still
// get only riverVersion, and existing ones never the new migration, while every other test passed. This fails
// until a goose migration moves riverVersion on.
func TestRiverVersionIsRiversLatest(t *testing.T) {
	migrator, err := rivermigrate.New(riverpgxv5.New(nil), nil)
	if err != nil {
		t.Fatal(err)
	}

	versions := migrator.AllVersions()
	if latest := versions[len(versions)-1].Version; latest != riverVersion {
		t.Errorf("River's latest migration is %d, but the app migrates to %d: add a goose migration that runs River's migrations up to %d", latest, riverVersion, latest)
	}
}

func TestPoolConfigConnectTimeout(t *testing.T) {
	tests := []struct {
		url  string
		want time.Duration
	}{
		{url: "postgres://app_api:secret@db:5432/app", want: connectTimeout},
		{url: "postgres://app_api:secret@db:5432/app?connect_timeout=12", want: 12 * time.Second},
	}

	for _, test := range tests {
		config, err := poolConfig(test.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := config.ConnConfig.ConnectTimeout; got != test.want {
			t.Errorf("%s: connect timeout = %v, want %v", test.url, got, test.want)
		}
	}
}
