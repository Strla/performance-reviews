// Package databasetest gives tests a throwaway Postgres database, set up by the app's own role bootstrap script.
//
// The tests of one package share a Postgres server, and each test gets a database of its own, copied from one the
// bootstrap script set up. A package that uses Start stops the server in its TestMain:
//
//	func TestMain(m *testing.M) {
//		m.Run()
//		databasetest.Stop()
//	}
package databasetest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"go.yaml.in/yaml/v4"
)

// The database the bootstrap script sets up, and the one the shared server's own connection uses.
const (
	bootstrapped = "app"
	maintenance  = "postgres"
)

// How long one attempt to start a server may take, and how many attempts there are. Docker Desktop now and then
// never publishes a new container's port, and waiting longer does not help, so a start that fails is tried again.
const (
	startTimeout  = 90 * time.Second
	startAttempts = 3
)

var rolePasswords = map[string]string{
	"app_owner":  "owner-password",
	"app_api":    "api-password",
	"app_auth":   "auth-password",
	"app_worker": "worker-password",
}

// Database is a database set up by deploy/postgres/bootstrap.sql, with a pool per role. Nothing is migrated yet.
type Database struct {
	// Container is the server's container. It is set only by StartServer: the server Start uses is shared.
	Container    *postgres.PostgresContainer
	SuperuserURL string
	Superuser    *pgxpool.Pool
	Owner        *pgxpool.Pool
	API          *pgxpool.Pool
	Auth         *pgxpool.Pool
	Worker       *pgxpool.Pool
}

// server is the Postgres server the tests of this binary share.
type server struct {
	container *postgres.PostgresContainer
	url       url.URL
	admin     *pgxpool.Pool
}

var (
	shared      *server
	sharedErr   error
	startShared sync.Once
	databases   atomic.Int64
)

// Start returns a new database on the server this test binary shares, removed when the test ends. Tests that
// create, change or drop roles, which belong to the whole server, use StartServer instead. Without Docker the test
// is skipped, except in CI, where a skipped test would look like a pass, so there it fails.
func Start(t *testing.T) *Database {
	t.Helper()
	skipWithoutDocker(t)

	startShared.Do(func() { shared, sharedErr = startSharedServer(context.Background()) })
	if sharedErr != nil {
		t.Fatal(sharedErr)
	}

	ctx := t.Context()
	name := fmt.Sprintf("test_%d", databases.Add(1))
	database := pgx.Identifier{name}.Sanitize()

	if _, err := shared.admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", database, pgx.Identifier{bootstrapped}.Sanitize())); err != nil {
		t.Fatal(err)
	}
	// Registered before the pools open, so it runs after they close.
	t.Cleanup(func() {
		if _, err := shared.admin.Exec(context.Background(), fmt.Sprintf("DROP DATABASE %s WITH (FORCE)", database)); err != nil {
			t.Errorf("drop the test database: %v", err)
		}
	})

	// A copy gets the default database-level privileges, not the template's, so the bootstrap script's are
	// granted again.
	for _, statement := range []string{
		"REVOKE ALL ON DATABASE %s FROM PUBLIC",
		"GRANT CONNECT, CREATE ON DATABASE %s TO app_owner",
		"GRANT CONNECT ON DATABASE %s TO app_api, app_auth, app_worker",
	} {
		if _, err := shared.admin.Exec(ctx, fmt.Sprintf(statement, database)); err != nil {
			t.Fatal(err)
		}
	}

	superuserURL := shared.url
	superuserURL.Path = "/" + name

	return open(t, nil, superuserURL.String())
}

// StartServer starts a Postgres server of the test's own, removed when the test ends, and returns its
// bootstrapped database. It is for tests that create, change or drop roles. Without Docker the test is skipped,
// except in CI.
func StartServer(t *testing.T) *Database {
	t.Helper()
	skipWithoutDocker(t)

	ctr, superuserURL, err := startContainer(t.Context(), bootstrapScript(t))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}

	return open(t, ctr, superuserURL.String())
}

// Stop removes the shared server, if a test started it. Run it in TestMain after the tests. Should a test binary
// end without it, the testcontainers reaper removes the container.
func Stop() {
	if shared == nil {
		return
	}

	shared.admin.Close()
	if err := testcontainers.TerminateContainer(shared.container); err != nil {
		fmt.Fprintf(os.Stderr, "databasetest: stop the shared server: %v\n", err)
	}
}

// RoleURL returns the URL that connects as role, one of app_owner, app_api, app_auth and app_worker.
func (d *Database) RoleURL(t *testing.T, role string) string {
	t.Helper()

	parsed, err := url.Parse(d.SuperuserURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.UserPassword(role, rolePasswords[role])

	return parsed.String()
}

// Open opens a pool that is closed when the test ends.
func Open(t *testing.T, url string) *pgxpool.Pool {
	t.Helper()

	pool, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	if err := pool.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}

	return pool
}

func open(t *testing.T, ctr *postgres.PostgresContainer, superuserURL string) *Database {
	t.Helper()

	database := &Database{Container: ctr, SuperuserURL: superuserURL}
	database.Superuser = Open(t, superuserURL)
	database.Owner = Open(t, database.RoleURL(t, "app_owner"))
	database.API = Open(t, database.RoleURL(t, "app_api"))
	database.Auth = Open(t, database.RoleURL(t, "app_auth"))
	database.Worker = Open(t, database.RoleURL(t, "app_worker"))

	return database
}

func skipWithoutDocker(t *testing.T) {
	t.Helper()

	if os.Getenv("CI") == "" {
		testcontainers.SkipIfProviderIsNotHealthy(t)
	}
}

// startSharedServer starts the server Start copies databases on. Nobody may connect to the bootstrapped database
// from then on: a copy fails while anyone is connected to its template.
func startSharedServer(ctx context.Context) (*server, error) {
	script, err := findBootstrapScript()
	if err != nil {
		return nil, err
	}

	ctr, superuserURL, err := startContainer(ctx, script)
	if err != nil {
		return nil, err
	}

	adminURL := *superuserURL
	adminURL.Path = "/" + maintenance
	admin, err := pgxpool.New(ctx, adminURL.String())
	if err == nil {
		_, err = admin.Exec(ctx, fmt.Sprintf("ALTER DATABASE %s WITH ALLOW_CONNECTIONS false", pgx.Identifier{bootstrapped}.Sanitize()))
	}
	if err != nil {
		if admin != nil {
			admin.Close()
		}
		return nil, errors.Join(err, testcontainers.TerminateContainer(ctr))
	}

	return &server{container: ctr, url: *superuserURL, admin: admin}, nil
}

// startContainer starts a Postgres server whose bootstrapped database the script set up, reachable only from this
// machine, and returns the superuser's URL for that database. A container that fails to start is removed.
func startContainer(ctx context.Context, script string) (*postgres.PostgresContainer, *url.URL, error) {
	image, err := ComposeImage("db")
	if err != nil {
		return nil, nil, err
	}

	var errs []error
	for attempt := 1; attempt <= startAttempts; attempt++ {
		ctr, superuserURL, err := startContainerOnce(ctx, image, script)
		if err == nil {
			return ctr, superuserURL, nil
		}

		err = fmt.Errorf("start Postgres, attempt %d of %d: %w", attempt, startAttempts, errors.Join(err, testcontainers.TerminateContainer(ctr)))
		fmt.Fprintf(os.Stderr, "databasetest: %v\n", err)
		errs = append(errs, err)
	}

	return nil, nil, errors.Join(errs...)
}

func startContainerOnce(ctx context.Context, image, script string) (*postgres.PostgresContainer, *url.URL, error) {
	ctr, err := postgres.Run(ctx, image,
		postgres.WithDatabase(bootstrapped),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("postgres"),
		postgres.WithInitScripts(script),
		testcontainers.WithEnv(map[string]string{
			"APP_DB_OWNER_PASSWORD":  rolePasswords["app_owner"],
			"APP_DB_API_PASSWORD":    rolePasswords["app_api"],
			"APP_DB_AUTH_PASSWORD":   rolePasswords["app_auth"],
			"APP_DB_WORKER_PASSWORD": rolePasswords["app_worker"],
		}),
		// Publish the port on the loopback address only, not on every address of the machine.
		testcontainers.WithHostConfigModifier(func(hostConfig *container.HostConfig) {
			hostConfig.PortBindings = network.PortMap{
				network.MustParsePort("5432/tcp"): {{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: "0"}},
			}
		}),
		// The image restarts Postgres after running the init scripts, so it is ready on the second message.
		testcontainers.WithWaitStrategyAndDeadline(startTimeout,
			wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(startTimeout),
			wait.ForListeningPort("5432/tcp").WithStartupTimeout(startTimeout),
		),
	)
	if err != nil {
		return ctr, nil, err
	}

	port, err := ctr.MappedPort(ctx, "5432/tcp")
	if err != nil {
		return ctr, nil, err
	}

	return ctr, &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword("postgres", "postgres"),
		Host:     net.JoinHostPort("127.0.0.1", port.Port()),
		Path:     "/" + bootstrapped,
		RawQuery: "sslmode=disable",
	}, nil
}

// bootstrapScript finds deploy/postgres/bootstrap.sql from the directory of the package under test.
func bootstrapScript(t *testing.T) string {
	t.Helper()

	script, err := findBootstrapScript()
	if err != nil {
		t.Fatal(err)
	}

	return script
}

func findBootstrapScript() (string, error) {
	root, err := moduleRoot()
	if err != nil {
		return "", err
	}

	return filepath.Join(root, "deploy", "postgres", "bootstrap.sql"), nil
}

// ComposeImage returns the image that compose.yaml runs for service, such as db, so that tests run the image
// that development runs, and that Dependabot updates there.
func ComposeImage(service string) (string, error) {
	root, err := moduleRoot()
	if err != nil {
		return "", err
	}

	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	content, err := dir.ReadFile("compose.yaml")
	if closeErr := dir.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}

	var compose struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(content, &compose); err != nil {
		return "", fmt.Errorf("read compose.yaml: %w", err)
	}

	image := compose.Services[service].Image
	if image == "" {
		return "", fmt.Errorf("compose.yaml names no image for the %s service", service)
	}

	return image, nil
}

// moduleRoot finds the directory of go.mod from the directory of the package under test.
func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no go.mod above the test's directory")
		}
		dir = parent
	}
}
