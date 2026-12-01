// Command performance-reviews runs the performance-reviews server and its maintenance commands.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/config"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/emailaddress"
	"github.com/strla/performance-reviews/internal/httpserver"
	"github.com/strla/performance-reviews/internal/jobs"
	"github.com/strla/performance-reviews/internal/mail"
	"github.com/strla/performance-reviews/internal/oidc"
	"github.com/strla/performance-reviews/web"
)

const usage = `Usage: performance-reviews <command>

Commands:
  serve                     serve the app at APP_URL as the app_api role (DATABASE_URL), start the
                            sessions of passkey sign-ins and single sign-ons as the app_auth role
                            (DATABASE_AUTH_URL), and run background jobs as the app_worker role
                            (DATABASE_WORKER_URL); migrations must have run. While there is no
                            organization, it logs a link that sets one up. With SMTP_HOST set (and
                            APP_SECRET), it emails sign-in codes; with OIDC_ISSUER set, it offers single
                            sign-on; TRUSTED_PROXIES names the reverse proxies in front of it.
  migrate                   run database migrations as the app_owner role (DATABASE_OWNER_URL) and exit
  admin setup-link          print a link that sets up the organization and its first admin
  admin login-link <email>  print a link that signs a person in and signs them out everywhere else,
                            for someone who lost access
  admin revoke-sign-ins <email>
                            sign a person out everywhere and remove their passkeys and single sign-on
                            links, for an account someone else took over; then send them a login-link
  admin promote <email>     make an active person an admin, when no admin can sign in any more
  healthcheck               exit 0 when the running server reports healthy
  version                   print the version

The admin commands run as the app_owner role (DATABASE_OWNER_URL), need APP_URL, and record what they did in
the audit log. LOG_LEVEL is debug, info (the default), warn or error.
`

// version is the app's version, which the image build sets to the commit with -ldflags "-X main.version=…".
var version = "dev"

func main() {
	var level slog.Level
	levelErr := level.UnmarshalText([]byte(cmp.Or(os.Getenv("LOG_LEVEL"), "info")))
	logger := slog.New(slog.NewJSONHandler(logOutput(os.Args[1:]), &slog.HandlerOptions{Level: level}))
	if levelErr != nil {
		logger.Error("LOG_LEVEL must be debug, info, warn or error", "error", levelErr)
		os.Exit(2)
	}

	if err := run(os.Args[1:], logger); err != nil {
		logger.Error("command failed", "error", err)
		os.Exit(1)
	}
}

// logOutput is where a command logs: serve's log is the app's output, on stdout; the other commands keep stdout
// for what they print, such as an admin link, so their log goes to stderr.
func logOutput(args []string) *os.File {
	if len(args) > 0 && args[0] == "serve" {
		return os.Stdout
	}

	return os.Stderr
}

func run(args []string, logger *slog.Logger) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("missing command")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)

	cfg := config.Load()

	switch args[0] {
	case "serve":
		return serve(ctx, cfg, logger)
	case "migrate":
		return migrate(ctx, cfg, logger)
	case "admin":
		return admin(ctx, cfg, args[1:])
	case "healthcheck":
		return healthcheck(ctx, cfg)
	case "version":
		fmt.Println(version)
		return nil
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func serve(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	startedAt := time.Now()
	appURL, err := config.ParseAppURL(cfg.AppURL)
	if err != nil {
		return err
	}

	if cfg.DatabaseURL == "" {
		return errors.New("DATABASE_URL is not set")
	}

	pool, err := database.OpenRequestPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := database.CheckRequestRole(ctx, pool); err != nil {
		return err
	}

	if err := database.CheckMigrated(ctx, pool); err != nil {
		return err
	}

	databaseVersion, appVersion, err := database.SchemaVersions(ctx, pool)
	if err != nil {
		return err
	}
	if databaseVersion > appVersion {
		// An older release running on a newer schema, as after rolling back: it may work, or fail on what
		// the newer migrations changed.
		logger.Warn("the database's schema is newer than this release of the app; run the release that migrated it",
			"database_version", databaseVersion, "app_version", appVersion)
	}

	if cfg.DatabaseAuthURL == "" {
		return errors.New("DATABASE_AUTH_URL is not set")
	}

	authPool, err := database.OpenAuthPool(ctx, cfg.DatabaseAuthURL)
	if err != nil {
		return err
	}
	defer authPool.Close()

	if err := database.CheckAuthRole(ctx, authPool); err != nil {
		return err
	}

	if cfg.DatabaseWorkerURL == "" {
		return errors.New("DATABASE_WORKER_URL is not set")
	}

	workerPool, err := database.OpenWorkerPool(ctx, cfg.DatabaseWorkerURL)
	if err != nil {
		return err
	}
	defer workerPool.Close()

	if err := database.CheckWorkerRole(ctx, workerPool); err != nil {
		return err
	}

	trustedProxies, err := config.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return err
	}

	mailer, codeSecret, email, err := emailSetup(cfg, appURL, logger)
	if err != nil {
		return err
	}

	singleSignOn, err := singleSignOnSetup(ctx, cfg, appURL, logger)
	if err != nil {
		return err
	}

	if err := config.RefuseExampleSettings(appURL, cfg); err != nil {
		return err
	}

	inserter, err := jobs.NewInserter()
	if err != nil {
		return err
	}

	store := database.NewStore(pool)
	if err := logSetupLink(ctx, store, appURL, logger); err != nil {
		return err
	}

	frontend, err := web.Dist()
	if err != nil {
		return err
	}

	handler, err := httpserver.New(httpserver.Config{
		AppURL:          appURL,
		Database:        pool,
		Store:           store,
		Auth:            db.New(authPool),
		Cookies:         auth.NewCookies(appURL),
		Jobs:            inserter,
		EmailCodeSecret: codeSecret,
		SingleSignOn:    singleSignOn,
		TrustedProxies:  trustedProxies,
		Frontend:        frontend,
		Logger:          logger,
		About:           api.About{Version: version, StartedAt: startedAt, SchemaVersion: appVersion, Email: email},
	})
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}

	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.ListenAddr, err)
	}

	worker, err := jobs.NewClient(jobs.Config{Pool: workerPool, Logger: logger, Mail: mailer, Secret: codeSecret, AppURL: appURL})
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	// The signal that ends ctx starts the worker's stop too.
	if err := worker.Start(ctx); err != nil {
		return errors.Join(fmt.Errorf("start the job worker: %w", err), listener.Close())
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(listener)
	}()
	logger.Info("listening", "addr", listener.Addr().String(), "version", version)

	var serveFailed error
	select {
	case serveFailed = <-serveErr:
	case <-ctx.Done():
		logger.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// The server and the worker stop side by side; each must let go of its connections before the deferred
	// pool closes return.
	stopped := make(chan error, 1)
	go func() {
		stopped <- stopJobs(shutdownCtx, worker, logger)
	}()

	var shutdownErr error
	if serveFailed == nil {
		if err := server.Shutdown(shutdownCtx); err != nil {
			// Requests still running would hold their database connections, and closing the pools waits for
			// those; closing the connections cancels the requests, within compose's 20 s stop grace period.
			logger.Warn("requests did not finish in time; closing their connections", "error", err)
			shutdownErr = errors.Join(err, server.Close())
		}
	}

	return errors.Join(serveFailed, shutdownErr, <-stopped)
}

// stopJobs stops the job worker: it takes no more jobs, and running ones are cancelled after the soft-stop
// timeout. Should they still not return before ctx ends, it cancels them at once and waits a little longer.
func stopJobs(ctx context.Context, worker *jobs.Client, logger *slog.Logger) error {
	err := worker.Stop(ctx)
	if err == nil {
		return nil
	}

	logger.Warn("background jobs did not stop in time; cancelling them", "error", err)
	cancelCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	return errors.Join(err, worker.StopAndCancel(cancelCtx))
}

// emailSetup returns what sends email, the key for the HMACs of sign-in codes, and the mail server the status
// page names. With no SMTP_HOST all three are nil: the app sends no email and offers no sign-in codes; passkeys and
// the admin's sign-in links still work.
func emailSetup(cfg config.Config, appURL *url.URL, logger *slog.Logger) (jobs.Mailer, []byte, *api.EmailAbout, error) {
	smtp, ok, err := cfg.SMTP()
	if err != nil {
		return nil, nil, nil, err
	}
	if !ok {
		logger.Info("email is not set up (no SMTP_HOST), so sign-in codes by email are off")
		return nil, nil, nil, nil
	}

	secret, err := config.ParseAppSecret(cfg.AppSecret)
	if err != nil {
		return nil, nil, nil, err
	}

	sender, err := mail.NewSender(smtp, appURL)
	if err != nil {
		return nil, nil, nil, err
	}

	logger.Info("sending email through SMTP", "host", smtp.Host, "port", smtp.Port, "security", smtp.Security, "from", smtp.From)
	return sender, secret, &api.EmailAbout{Host: smtp.Host, Port: smtp.Port, From: smtp.From}, nil
}

// singleSignOnSetup returns the identity provider people may sign in with, or nil without OIDC_ISSUER. It reads
// the provider's discovery document in the background, and only logs when the provider cannot be reached yet:
// the app starts anyway, and asks again on the first sign-in.
func singleSignOnSetup(ctx context.Context, cfg config.Config, appURL *url.URL, logger *slog.Logger) (*oidc.Provider, error) {
	settings, ok, err := cfg.OIDC(appURL)
	if err != nil {
		return nil, err
	}
	if !ok {
		logger.Info("single sign-on is not set up (no OIDC_ISSUER)")
		return nil, nil
	}

	provider := oidc.New(settings, appURL, nil)
	logger.Info("single sign-on with an identity provider", "name", settings.Name, "issuer", settings.Issuer,
		"redirect_uri", appURL.JoinPath(oidc.CallbackPath).String())
	go func() {
		err := provider.Discover(ctx)
		switch {
		case errors.Is(err, oidc.ErrMisconfigured):
			logger.Error("single sign-on cannot work until OIDC_ISSUER is fixed", "error", err)
		case err != nil:
			logger.Warn("the identity provider cannot be reached yet; single sign-on tries again when someone signs in", "error", err)
		}
	}()

	return provider, nil
}

// logSetupLink logs a link that sets up the organization and its first admin, while there is none. Anyone
// who can read the log can use it, as anyone who can start the server could set it up.
func logSetupLink(ctx context.Context, store *database.Store, appURL *url.URL, logger *slog.Logger) error {
	token, hash := auth.NewToken()

	var expiresAt time.Time
	err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
		var err error
		expiresAt, err = q.CreateSetupLink(ctx, hash)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create a setup link: %w", err)
	}

	logger.Info("no organization yet: open the setup link to create it and its first admin; "+
		"once it expires, restart the server or run the admin setup-link command for a new one",
		"link", auth.SetupLink(appURL, token), "expires_at", expiresAt)

	return nil
}

func migrate(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	// compose gives migrate APP_URL too; without one, as with your own Postgres, the check waits for serve.
	if appURL, err := config.ParseAppURL(cfg.AppURL); err == nil {
		if err := config.RefuseExampleSettings(appURL, cfg); err != nil {
			return err
		}
	}

	pool, err := openOwnerPool(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()

	applied, err := database.Migrate(ctx, pool)
	if err != nil {
		return err
	}

	logger.Info("database is up to date", "applied", applied)
	return nil
}

// admin runs an admin command. It prints the link alone on stdout, so a script can use it, and the rest on
// stderr.
func admin(ctx context.Context, cfg config.Config, args []string) error {
	var email string
	switch {
	case len(args) == 1 && args[0] == "setup-link":
	case len(args) == 2 && args[0] == "login-link":
		normalized, err := normalizedEmail(args[1])
		if err != nil {
			return err
		}
		email = normalized
	case len(args) == 2 && args[0] == "revoke-sign-ins":
		normalized, err := normalizedEmail(args[1])
		if err != nil {
			return err
		}
		return revokeSignIns(ctx, cfg, normalized)
	case len(args) == 2 && args[0] == "promote":
		normalized, err := normalizedEmail(args[1])
		if err != nil {
			return err
		}
		return promote(ctx, cfg, normalized)
	default:
		fmt.Fprint(os.Stderr, usage)
		return errors.New("usage: admin setup-link, admin login-link <email>, admin revoke-sign-ins <email>, or admin promote <email>")
	}

	appURL, err := config.ParseAppURL(cfg.AppURL)
	if err != nil {
		return err
	}

	token, hash := auth.NewToken()
	var link string
	var expiresAt time.Time
	err = asOwner(ctx, cfg, func(queries *db.Queries) error {
		var err error
		if email == "" {
			link = auth.SetupLink(appURL, token)
			expiresAt, err = queries.CreateSetupLink(ctx, hash)
			if errors.Is(err, pgx.ErrNoRows) {
				return errors.New("setup is already done; to sign someone in, run: admin login-link <email>")
			}
			return err
		}

		link = auth.SignInLink(appURL, token)
		expiresAt, err = queries.CreateLoginLink(ctx, db.CreateLoginLinkParams{LinkHash: hash, Email: email})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no active person has the email address %q", email)
		}
		if err != nil {
			return err
		}
		return recordCommandLineEvent(ctx, queries, "sign_in_link.created", email, nil)
	})
	if err != nil {
		return fmt.Errorf("create the link: %w", err)
	}

	fmt.Println(link)
	fmt.Fprintf(os.Stderr, "The link works once, until %s.\n", expiresAt.UTC().Format("2006-01-02 15:04 MST"))

	return nil
}

// normalizedEmail returns typed in the form the app stores addresses, or why it is not an address.
func normalizedEmail(typed string) (string, error) {
	email, ok := emailaddress.Normalize(typed)
	if !ok {
		return "", fmt.Errorf("%q is not an email address such as name@example.com", typed)
	}
	return email, nil
}

// revokeSignIns signs the person with email out everywhere and removes every way they sign in but a new sign-in
// link: their passkeys, their single sign-on links and their unused sign-in links. It is for an account someone
// else took over, who may have added a passkey of their own.
func revokeSignIns(ctx context.Context, cfg config.Config, email string) error {
	var revoked db.RevokeSignInsRow
	err := asOwner(ctx, cfg, func(queries *db.Queries) error {
		var err error
		revoked, err = queries.RevokeSignIns(ctx, email)
		if err != nil {
			return err
		}
		if revoked.People == 0 {
			return fmt.Errorf("no one has the email address %q", email)
		}
		return recordCommandLineEvent(ctx, queries, "person.sign_ins_revoked", email, map[string]any{
			"sessions": revoked.Sessions, "passkeys": revoked.Passkeys, "single_sign_on_accounts": revoked.Accounts,
		})
	})
	if err != nil {
		return fmt.Errorf("revoke the sign-ins: %w", err)
	}

	fmt.Printf("Ended %d sessions, removed %d passkeys and %d single sign-on links of %s.\n", revoked.Sessions, revoked.Passkeys, revoked.Accounts, email)
	fmt.Fprintf(os.Stderr, "To let them back in, send them a link from: admin login-link %s\n", email)
	return nil
}

// promote makes the active person with email an admin: the way back in when no admin can sign in any more.
func promote(ctx context.Context, cfg config.Config, email string) error {
	var previous string
	err := asOwner(ctx, cfg, func(queries *db.Queries) error {
		promoted, err := queries.PromotePerson(ctx, email)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no active person has the email address %q", email)
		}
		if err != nil {
			return err
		}
		previous = promoted.PreviousRole
		if previous == "admin" {
			return nil
		}
		return recordCommandLineEvent(ctx, queries, "person.role_changed", email, map[string]any{"from": previous, "to": "admin"})
	})
	if err != nil {
		return fmt.Errorf("make an admin: %w", err)
	}

	if previous == "admin" {
		fmt.Printf("%s is an admin already.\n", email)
	} else {
		fmt.Printf("%s is now an admin.\n", email)
	}
	return nil
}

// asOwner runs fn in one transaction as app_owner, the role of the admin commands, once migrations have run.
func asOwner(ctx context.Context, cfg config.Config, fn func(*db.Queries) error) error {
	pool, err := openOwnerPool(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := database.CheckMigrated(ctx, pool); err != nil {
		return err
	}

	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		return fn(db.New(tx))
	})
}

// recordCommandLineEvent adds to the audit log something an admin command did to the person with email.
func recordCommandLineEvent(ctx context.Context, queries *db.Queries, action, email string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	encoded, err := json.Marshal(details)
	if err != nil {
		return err
	}

	_, err = queries.RecordCommandLineEvent(ctx, db.RecordCommandLineEventParams{Action: action, Email: email, Details: encoded})
	return err
}

// openOwnerPool connects as app_owner, the only role that may run migrations and admin commands.
func openOwnerPool(ctx context.Context, cfg config.Config) (*pgxpool.Pool, error) {
	if cfg.DatabaseOwnerURL == "" {
		return nil, errors.New("DATABASE_OWNER_URL is not set")
	}

	pool, err := database.OpenOwnerPool(ctx, cfg.DatabaseOwnerURL)
	if err != nil {
		return nil, err
	}

	if err := database.CheckOwnerRole(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}

	return pool, nil
}

func healthcheck(ctx context.Context, cfg config.Config) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	address := "http://" + localAddress(cfg.ListenAddr) + httpserver.HealthPath
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}

	_, copyErr := io.Copy(io.Discard, response.Body)
	closeErr := response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned %s", response.Status)
	}

	return errors.Join(copyErr, closeErr)
}

func localAddress(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return listenAddr
	}

	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}

	return net.JoinHostPort(host, port)
}
