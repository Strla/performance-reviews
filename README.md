# Performance Reviews

Self-hosted, open-source performance reviews, 1:1s, goals and feedback, installed as one container plus Postgres.

> **Status:** early development. Working name; the product name is not chosen yet.

## Planned features

- **Review cycles:** self, manager, peer and upward reviews; peer nomination with manager approval; a ratings overview before release; acknowledgement.
- **1:1s:** shared agenda, private notes, action items that carry over to the next meeting.
- **Goals:** company, team and personal goals with key results and check-ins.
- **Feedback:** public praise and private feedback.
- **Privacy:** visibility rules enforced in the server and again by Postgres row-level security; GDPR access-request export, retention and erasure.

## Built so far

- One Go binary that runs migrations, serves the API and serves the embedded React frontend.
- `GET /api/health`, defined in the OpenAPI contract, reporting whether the database answers.
- A TypeScript client generated from the same contract: TanStack Query hooks, and Zod schemas that check every successful JSON response (the page checks error bodies with the same schemas).
- API errors as problem details (RFC 9457, `application/problem+json`), including unknown routes, wrong methods, oversized bodies and handler panics, with internal causes logged, never sent. No API response may be cached.
- Migrations that are safe when several instances start at once (Postgres advisory lock), and that give up rather than queue behind a lock.
- Separate database roles for migrations, requests and jobs, checked at startup, with time limits on every request; a `people` table; and sqlc-generated queries, each request's in one transaction (plus one statement that checks a signed-in session). Every API request is cancelled after 30 seconds, and connecting to the database gives up after 5.
- Background jobs with [River](https://riverqueue.com) (open-source edition) in the same process, as their own database role: every 15 minutes one deletes sessions, sign-in links, passkey requests, codes and rate-limit counts that are no longer needed, and another emails sign-in codes. At shutdown, running jobs get 10 seconds before they are cancelled.
- Sign-in codes by email, over SMTP with go-mail: 6 digits, 10 minutes, tied to the browser that asked, stored only as an HMAC, with limits per address and per client counted in Postgres, so they hold across instances.
- Sign-in backend: first-admin setup with a one-time link that the server logs while there is no organization, sign-in links for recovery from an admin command, sessions in an HttpOnly, SameSite=Strict cookie (30 days at most, 7 days idle), sign-out, and `GET /api/me`. Only token hashes are stored. Requests that change data from another site's page are rejected.
- Passkeys: signing in with one without typing a user name, a suggestion to create one right after setup or a sign-in link, and a Security page (from the account menu) to add, rename and delete them. They use the browser's own WebAuthn JSON helpers (Chrome and Edge 129, Firefox 119, Safari 18.4); older browsers keep sign-in links. go-webauthn checks every response; each ceremony is stored on the server for 5 minutes and can be finished once, and only in the browser that started it, which can have a sign-in open in each of its tabs. One client may start 60 passkey sign-ins in 15 minutes, so that no one can use up the open sign-ins everyone shares. Adding or deleting a passkey needs a sign-in from the last 10 minutes, so someone who borrows a signed-in computer cannot add their own; the Security page then offers to sign in again. With email set up, the person gets an email about every passkey added or removed. Only a separate database role, `app_auth`, may start the session of a passkey sign-in that the server verified, so injected SQL through the request role cannot sign in as anyone.
- Single sign-on with one identity provider through OpenID Connect, such as Google Workspace, Microsoft Entra ID or Keycloak, with go-oidc: the authorization code flow with PKCE, a state and a nonce, each sign-in stored on the server for 10 minutes and finished once, in the browser that started it. A person's account at the provider is identified by its issuer and subject; its first sign-in links it to the active person with the same email, and only when the provider vouches for the address. The sign-in page puts its button first, and says why when a sign-in comes back without signing anyone in.
- Setup and sign-in pages (a single sign-on button when an identity provider is set up, an email field for codes that also suggests the person's passkeys, then a step for the code), and a signed-in shell with a sidebar, the account menu and light, dark or system themes; every string translatable, and status colours (on track, at risk, behind, recognition, inactive) as named theme tokens.
- People and departments through the API: admins add people, change their name, email, job title, department, manager and role, deactivate and reactivate them, and add, rename and delete departments; everyone sees the active people, admins also those deactivated. Managers are not a role: anyone with reports is one. Reporting lines live in a closure table, `reporting_paths`, which triggers keep equal to the managers, so "everyone below X" is one indexed lookup. The database refuses a manager who reports to the person (also when two admins make the change at the same moment), an active person under a deactivated manager, and an organization without an active admin. Deactivating someone moves their direct reports to another manager, by default their own, and ends their sessions; an admin cannot deactivate themself. When an admin changes someone's email address, the old address gets a notice, and someone made an admin hears of it. Every rule about who may do what lives in one policy package (`internal/policy`), with a test per role.
- Pages for people and departments: a People list with search that ignores accents, filters, sorting and paging kept in the address; a page for each person with their details, reporting line and direct reports; dialogs to add, edit, deactivate and reactivate people; and a Departments page for admins.
- Importing people from a CSV file (`internal/peopleimport`), as Excel saves it in English or European settings: commas, semicolons or tabs, a byte-order mark, a `sep=` line, CRLF or bare CR line ends. A file in another encoding than UTF-8, an Excel workbook or UTF-16 text is refused with a message that says how to save it. The server first shows what importing would do, row by row: who is added or updated and which fields change, and each problem (a manager who is nowhere, deactivated or in a loop, the same address twice, an organization left without an admin) on its row. Then it imports exactly that, all rows or none, or nothing if people changed meanwhile. Rows match people by address; a column the file leaves out leaves that field alone, an empty cell clears it, people not in the file stay, and no address changes. A template and an export with the same columns download from the app, and an export imports back unchanged. Values that a spreadsheet would run as formulas start with a tab (OWASP, CSV injection).
- An append-only audit log, `audit_events`, written in the same transaction as each change: who (a person, the server's command line or the app itself), what, to whom, when and from which address. It records IDs, the names of changed fields, old and new IDs and roles, and counts, never a person's name, address or other text typed about them; department events keep the department's name, so a deleted one can still be named. The request role can add events only as the signed-in person, and only admins read them. Nobody can change an event, and only a daily background job deletes one, once it is older than the organization's retention: 365 days by default, between 180 and 1,095 (CNIL's recommendation on logs, délibération 2021-122, is six months to a year, up to three years for internal control); it records how many it deleted. To keep events longer or shorter, set `organizations.audit_retention_days` as `app_owner`. Admins read the log on an Audit log page, newest first, 50 events at a time, filtered by action or person; each person's page links to their history.
- A Status page for admins: what needs attention first (background jobs that failed for good or wait too long, email being off, a database migrated by a newer release, a single admin), then the app's version and start time, the PostgreSQL and schema versions, the mail server and identity provider in use, how many people are active, deactivated and admins, the audit log's retention, and the background jobs: how many wait, run, are scheduled or failed, how long the oldest has waited, and the last errors of failed jobs, never their arguments, which may hold an address.
- Row-level security on people, departments, organizations and the audit log. The database works out the current person from the session itself: the server passes the session's token hash, never a person's id, and the request role cannot read sessions or links, so injected SQL cannot pick whom to act as. It could still reuse the hash of the request it runs in, and a database that logs statements with their parameters records the hashes, so such logs need the same care as the database.
- Security headers (strict Content-Security-Policy, nosniff, no referrer), read and write timeouts, body limits, JSON request logs. In compose, the app runs on a read-only filesystem without Linux capabilities.
- Tests against a real Postgres in Docker, frontend tests in a real Chromium with axe-core accessibility checks of every screen in both themes, end-to-end tests of setup, sign-out, link sign-in, passkeys (with Chromium's virtual authenticator), codes by email (read from Mailpit) and single sign-on (with Dex) against the built image that fails on any console error or Content-Security-Policy violation, CI with the race detector, golangci-lint, govulncheck, actionlint, oxlint, `pnpm audit`, checks that generated code, `go.mod` and the versions across files agree, and a smoke test that builds the image, starts it with Postgres and loads the page. A weekly workflow audits every frontend dependency and checks the Go code and its tools with govulncheck.

## Target architecture

The parts below the API are planned, not built yet.

```mermaid
flowchart LR
    browser[Browser: React SPA] -->|JSON| api
    subgraph app[One Go binary]
        frontend[Embedded frontend]
        api[HTTP API from OpenAPI] --> policy[Policy module, planned] --> queries[Queries, planned]
        jobs[Job workers] --> queries
    end
    browser -->|loads| frontend
    queries -->|SQL, row-level security| db[(Postgres)]
```

| Layer | Choice |
| --- | --- |
| Backend | Go 1.27.4, standard library router |
| API contract | OpenAPI 3.1 in `api/openapi.yaml`; server code generated by oapi-codegen, client by orval |
| Database | Postgres 19, pgx, sqlc, goose migrations embedded in the binary |
| Frontend | React 19, TypeScript, Vite, Tailwind CSS and shadcn/ui on Base UI, TanStack Router and Query, react-hook-form, Zod, i18next; embedded in the binary with `go:embed` |
| Image | Static binary on distroless |

## Quick start

Requires Docker.

```bash
[ -f .env ] || cp .env.example .env
docker compose up --build
```

The app runs at http://localhost:8080; to publish it on another port, set `APP_PORT` in `.env` and `APP_URL` to match, such as `APP_PORT=8081` and `APP_URL=http://localhost:8081`. The first line never overwrites an existing `.env`.

While there is no organization, the app logs a setup link that creates the organization and its first admin; open it to set up and sign in. It works once and for an hour, and a new one replaces the one before. `docker compose logs app` shows it, and `docker compose run --rm migrate admin setup-link` prints a new one. For anything beyond trying it out, replace the passwords in `.env` with your own (`openssl rand -hex 24`) before the first start: they go into connection URLs, so keep them to letters and digits, because characters such as `@ / # % $` break the URLs or compose's variable substitution.

To update, pull the new code and run `docker compose up --build` again; an install from before passkeys needs [one step first](#updating-an-install-from-before-passkeys). The build also pulls newer base images, which carry Go's and the runtime image's security fixes, and the `migrate` service applies any new migrations before the app starts. Compose names the project `performance-reviews` whatever the folder is called, so the data stays in the volume `performance-reviews_db-data`; container logs rotate at 5 files of 20 MB each. `docker compose pull --ignore-buildable` fetches a newer Postgres image without trying to pull the app's image, which is built locally.

## Serving it to other people

First replace the development values from `.env.example`: `APP_SECRET` (`openssl rand -hex 32`), the database passwords (`openssl rand -hex 24`; a database created with the old ones keeps them, so set them with `ALTER ROLE … PASSWORD` too) and the Mailpit email settings. Unless `APP_URL` is localhost, the app refuses to start with any of them.

Compose publishes the app on `127.0.0.1:8080` only, because the app speaks plain HTTP and Docker's published ports bypass host firewalls such as ufw. To serve it to others, put a reverse proxy with TLS in front of it. [Caddy](https://caddyserver.com/docs/automatic-https) on the same host gets and renews a certificate by itself:

```
reviews.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

Caddy needs a DNS record for the name pointing at the server, and ports 80 and 443 open. Set `APP_URL` in `.env` to the address people use, here `https://reviews.example.com`: sign-in links start with it, and over HTTPS the session cookie is a `Secure`, `__Host-` cookie, and every response tells browsers to use only HTTPS for a year (HSTS). The app refuses to start with an `http://` address other than localhost, and with an IP address, because browsers allow passkeys only for host names.

Passkeys belong to `APP_URL`'s host name. Changing only the port or the scheme keeps them working; changing the host name, say from `reviews.example.com` to `people.example.com`, makes every passkey stop working, and people need a sign-in link to add new ones.

The app limits how often one client may ask for sign-in codes, and it tells clients apart by address. Through Docker's published port, every request seems to come from the compose network's gateway, such as `172.21.0.1`, so with a proxy in front, set `TRUSTED_PROXIES` in `.env` to that network: `172.16.0.0/12` covers the networks Docker makes by default, and `docker network inspect performance-reviews_default` shows the one in use. The app then takes the client from `X-Forwarded-For`: the right-most address that is not a trusted proxy, since clients can forge the rest. Caddy and nginx's `$proxy_add_x_forwarded_for` both append the address they saw. Left empty, every client behind the proxy shares one limit.

### Email

The app sends one kind of email so far: sign-in codes. Without `SMTP_HOST` it sends none, and the sign-in page offers no codes; passkeys and the admin's sign-in links still work.

| Setting | Meaning |
| --- | --- |
| `SMTP_HOST`, `SMTP_PORT` | the mail server; the port defaults to 587, 465 or 25 by `SMTP_SECURITY` |
| `SMTP_SECURITY` | `starttls` (the default: plain connection, then STARTTLS, refused without it), `tls` (TLS from the start) or `none` |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | the sign-in to the server, both or neither |
| `SMTP_FROM`, `SMTP_FROM_NAME` | the sender's address, in a domain the server may send for (SPF, DKIM), and its name, by default "Performance Reviews" |
| `APP_SECRET` | needed with `SMTP_HOST`; generate it with `openssl rand -hex 32` |

`.env.example` sends everything to [Mailpit](https://mailpit.axllent.org), which compose starts with the `mail` profile (`COMPOSE_PROFILES=mail`); it keeps the email and shows it at http://localhost:8025. A real install sets its own server and removes `COMPOSE_PROFILES`.

### Single sign-on

People can sign in with one identity provider through OpenID Connect. Without `OIDC_ISSUER` single sign-on is off; passkeys, codes and sign-in links work either way, so a provider that is down never locks anyone out.

| Setting | Meaning |
| --- | --- |
| `OIDC_ISSUER` | the provider's issuer; see each provider below |
| `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` | the app's registration at the provider, as a confidential web application |
| `OIDC_NAME` | what the sign-in button calls the provider; Google and Microsoft are named by default, others "SSO" |
| `OIDC_GOOGLE_DOMAIN` | Google only, and required: the company's Google Workspace domain |

Register `APP_URL` followed by `/api/auth/oidc/callback` as the redirect URI, such as `https://reviews.example.com/api/auth/oidc/callback`; the app logs it at start. The app asks the provider for the `openid` and `email` scopes, sends a PKCE challenge, and keeps none of the provider's tokens.

The app never creates people from single sign-on. A person's first sign-in links their account at the provider to the active person with the same email, compared without regard to letter case, and only when the provider vouches that the address belongs to the account; from then on the account signs in by its issuer and subject, whatever its email becomes, and the person's own address in the app never changes because of it. A person has at most one account at each provider. Signing out ends the session in this app only, and deactivating someone at the provider ends nothing here: deactivate them in the app too.

- **Google Workspace.** In the Google Cloud console, create an OAuth client of type "Web application" with the redirect URI, preferably in a project inside the company's organization with an "Internal" consent screen. Set `OIDC_ISSUER=https://accounts.google.com` and `OIDC_GOOGLE_DOMAIN` to the Workspace domain: the app refuses accounts whose `hd` claim names another domain or none, so a personal Google account made on a work address never signs in. An address counts when Google says `email_verified`.
- **Microsoft Entra ID.** Register a single-tenant application with a "Web" redirect URI and a client secret, and under "Token configuration" add the optional claims `email` and `xms_edov` to the ID token. Set `OIDC_ISSUER=https://login.microsoftonline.com/<directory (tenant) ID>/v2.0`; the app refuses `common`, `organizations` and `consumers`, and tokens from another tenant. Entra has no `email_verified`, and any tenant's admins can set a user's email, so an address counts only when `xms_edov` says Microsoft verified the owner of its domain.
- **Keycloak**, and other providers. Create a confidential client (client authentication on) with the standard flow, the redirect URI and PKCE method S256, and set `OIDC_ISSUER` to the realm's URL, such as `https://sso.example.com/realms/acme`. An address counts when the token says `email_verified`, so turn on "Verify email" in the realm, and leave self-registration off unless every address is verified.

## Signing in

| Situation | What to do |
| --- | --- |
| First start, no organization yet | Open the setup link from the app's log, or from `docker compose run --rm migrate admin setup-link`. It works once and for an hour; a new link replaces the one before. |
| Someone lost access | `docker compose run --rm migrate admin login-link ana@example.com` prints a sign-in link for that person. It works once and for 15 minutes, and signs them out everywhere else. |
| Someone lost a device | Deleting the device's passkey on the Security page signs them out on every other device; the API's `DELETE /api/me/other-sessions` does that without deleting anything. |
| Someone else may have taken over an account | `docker compose run --rm migrate admin revoke-sign-ins ana@example.com` ends the person's sessions and removes their passkeys and single sign-on links, which someone else may have added; then send them a new link with `admin login-link`. |
| No admin can sign in any more | `docker compose run --rm migrate admin promote ana@example.com` makes an active person an admin. The app itself never lets the last active admin be demoted or deactivated. |
| Everyday sign-in | A passkey, from the email field's suggestions or "Sign in with a passkey" on the sign-in page. After setup, a sign-in link or a code, the app suggests creating a passkey to anyone who has none; Security, in the account menu, lists them. |
| Single sign-on | With an identity provider set up, a person signs in there and comes back signed in; their first sign-in links their account by email. |
| Signing in by email | With email set up, the sign-in page asks for an address and emails a 6-digit code, which works for 10 minutes, once, and only in the browser that asked for it. The same field offers the person's passkeys among its suggestions, where the browser can. |

Codes by email are a convenience with a single factor: anyone who can read the person's email can sign in as them. NIST's guidelines go further and do not accept email as an authenticator at all (SP 800-63B-4, 3.1.3.1), so passkeys and single sign-on are the stronger ways in. The app keeps a code from being guessed: the database stores only an HMAC of it, keyed by `APP_SECRET`; five wrong tries use a code up; an address gets one code a minute and five an hour, counting only the codes actually sent, and 20 wrong codes a day lock it until the next day (UTC); a client may ask 30 times and be wrong 60 times in 15 minutes, and a client over its limit counts against no one's address. The answer to a request is the same whether or not the address belongs to anyone, and so is the answer to a wrong code: every request gets a code that can be tried, which is emailed only to an active person. The email goes out from a background job, so its timing tells nothing either. A code signs in the person it was sent to, even if the address later moves to someone else.

Deactivating a person ends their sessions, their unused sign-in links and their open passkey requests, so reactivating them later restores none of these. The admin commands run as `app_owner`, so a server running as `app_api` cannot make sign-in links for anyone. Every link carries its token after `#`, which browsers never send to a server, so it stays out of access logs and proxies.

## Database roles

The app never connects as a superuser. [`deploy/postgres/bootstrap.sql`](deploy/postgres/bootstrap.sql) creates four roles, and compose runs it when it creates the database volume:

| Role | Used by | Can |
| --- | --- | --- |
| `app_owner` | the `migrate` command (`DATABASE_OWNER_URL`), run by the one-off `migrate` service | own the tables and change the schema |
| `app_api` | the `serve` command (`DATABASE_URL`) | read and write only what each migration grants it, through row-level security; sessions and links only through database functions |
| `app_auth` | the `serve` command (`DATABASE_AUTH_URL`), for passkey sign-ins and single sign-on only | start the session of a passkey sign-in or a single sign-on that the server verified, through six database functions, and read the passkeys' public keys; nothing else |
| `app_worker` | the `serve` command (`DATABASE_WORKER_URL`), for background jobs | work River's job queue, and delete expired sign-ins through one database function |

`app_api` also adds jobs to River's queue in the transaction that needs them, so it can read every job's row and set a job's kind; a job holds IDs, never codes or tokens, and an address only in the notice that an admin changed someone's email address, which goes to the old one; River deletes a finished job after a day.

`migrate` refuses to run as any role but `app_owner`. `serve` refuses to start if `DATABASE_URL` does not use `app_api`, `DATABASE_AUTH_URL` does not use `app_auth` or `DATABASE_WORKER_URL` does not use `app_worker`, if any of them is, or is a member of, a superuser, a role that bypasses row-level security or another of the app's roles, if it owns tables, or if a migration has not been applied. The app sets its session time limits itself when it connects; a setting in the database URL overrides one, written either as `&statement_timeout=30s` or as `&options=-c%20statement_timeout%3D30s`.

### Using your own Postgres

For example AWS RDS, Cloud SQL or Azure, where there is no superuser. It needs PostgreSQL 18 or newer, and psql 15 or newer for the setup script.

1. Put the admin's login in [`~/.pgpass`](https://www.postgresql.org/docs/current/libpq-pgpass.html) and the four role passwords in a file only you can read, so neither ends up in your shell history:

   ```bash
   # bootstrap.env (chmod 600)
   APP_DB_OWNER_PASSWORD=...
   APP_DB_API_PASSWORD=...
   APP_DB_AUTH_PASSWORD=...
   APP_DB_WORKER_PASSWORD=...
   ```

2. Create the database and run the script once as the admin:

   ```bash
   psql -h db.example.com -U admin -d postgres -c 'CREATE DATABASE app'
   (set -a; . ./bootstrap.env; set +a; psql -h db.example.com -U admin -d app -f deploy/postgres/bootstrap.sql)
   ```

3. Build the image, then run it without compose's database, with the URLs in env files:

   ```bash
   docker build -t performance-reviews:local .
   docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges --env-file migrate.env performance-reviews:local migrate
   docker run -d --restart unless-stopped --log-driver local --read-only --cap-drop ALL --security-opt no-new-privileges \
     -p 127.0.0.1:8080:8080 --env-file app.env performance-reviews:local
   ```

   The binary writes no files and listens above port 1024, so it runs on a read-only filesystem with no Linux capabilities, as compose runs it. The Dockerfile pins its base images by digest, so `--pull` is not needed; the image's health check runs its `healthcheck` command.

   `migrate.env` holds `DATABASE_OWNER_URL` (as `app_owner`) and `app.env` holds `DATABASE_URL` (as `app_api`), `DATABASE_AUTH_URL` (as `app_auth`) and `DATABASE_WORKER_URL` (as `app_worker`); both hold `APP_URL`. The admin commands use `migrate.env`: `docker run --rm --env-file migrate.env performance-reviews:local admin setup-link`.

Managed Postgres usually requires TLS: RDS rejects unencrypted connections from PostgreSQL 15 on, so `sslmode=disable` from `.env.example` fails there. Use `sslmode=verify-full&sslrootcert=/certs/global-bundle.pem` and mount the provider's CA bundle into the container (`-v ./global-bundle.pem:/certs/global-bundle.pem:ro`); the image's own CA list does not include the RDS certificate authorities.

The app matches email addresses whatever the case of their ASCII letters: it compares `lower(email)` under the C collation, which changes only A to Z, the same on every machine. Look-alike letters such as the Turkish dotted İ never match an i, and moving the database between servers or images needs no `REINDEX`.

Before storing or comparing an address, from a form, an admin command or an identity provider, the app brings it to one form: Unicode Normalization Form C, with the domain in Unicode as IDNA maps it for lookup (UTS #46), which lowercases it. So `ana@Bücher.de`, `ana@xn--bcher-kva.de` and `ana@bücher.de` are one address, stored as the last.

### Updating an install from before passkeys

Passkeys brought the `app_auth` role, which the setup script creates; until it exists, `migrate` stops with "the database role app_auth does not exist". The script is safe to run again, so add the role by running it once more:

1. Add a password for the role to `.env`, as `.env.example` shows: `APP_DB_AUTH_PASSWORD=` followed by `openssl rand -hex 24`.
2. Recreate the database container, so it gets the new password, and run the script in it; the data stays in its volume:

   ```bash
   docker compose up --detach --wait db
   docker compose exec db psql -U postgres -d app -f /docker-entrypoint-initdb.d/10-bootstrap.sql
   docker compose up --build
   ```

With your own Postgres, add `APP_DB_AUTH_PASSWORD` to `bootstrap.env`, run the script again as step 2 of "Using your own Postgres" does (without `CREATE DATABASE`), and add `DATABASE_AUTH_URL` to `app.env`.

### Updating an install from before background jobs

The setup script has always created `app_worker`, so compose needs nothing new: it gives the app `DATABASE_WORKER_URL` from `APP_DB_WORKER_PASSWORD`, and `migrate` creates River's tables. With your own Postgres, add `DATABASE_WORKER_URL` (as `app_worker`) to `app.env`.

### Upgrading an older compose volume

The setup script only runs on a new volume. If you used compose before the roles existed, recreate the volume once. This deletes the database and all its data. Every compose command, `down` included, needs the passwords, so create `.env` first:

```bash
[ -f .env ] || cp .env.example .env
docker compose down --volumes
```

## Development

Requires Go 1.27 (the go command fetches the 1.27.4 toolchain that `go.mod` asks for), Node 26 (the version in `.nvmrc`, so `nvm use` picks it), pnpm 12 (it switches to the version in `web/package.json`), Docker and [golangci-lint v2.15.0](https://golangci-lint.run/docs/welcome/install/) for `make lint`.

```bash
[ -f .env ] || cp .env.example .env
make web                                  # build the frontend into web/dist
docker compose up db mailpit -d           # Postgres on 127.0.0.1:55432 (DB_PORT in .env), Mailpit on 1025 and 8025
set -a && . ./.env && set +a
export SMTP_HOST=localhost                # Mailpit, as seen from outside compose
go run ./cmd/performance-reviews migrate  # as app_owner
go run ./cmd/performance-reviews serve    # as app_api, app_auth and app_worker; API and frontend on 127.0.0.1:8080
```

For frontend work, run `pnpm dev` in `web/`; Vite proxies `/api` to the Go server on port 8080. Sign-in links point at `APP_URL`, so to sign in through Vite's port, replace `localhost:8080` in the link with `localhost:5173`. A passkey works only on the origin `APP_URL` names, so to try passkeys through Vite, start the server with `APP_URL=http://localhost:5173`.

The frontend tests run in a real Chromium; install it once with `cd web && pnpm exec playwright install --only-shell chromium`.

Tools that are not part of the app, sqlc and actionlint, have their own module in `tools/`, so their dependencies never mix with the app's. Run them with `go -C tools tool <name>`; the Makefile does.

sqlc reads the migrations as its schema and parses them with the PostgreSQL 17 grammar, so syntax new in PostgreSQL 18 or later breaks `make generate`, in migrations and in queries. Column defaults such as `DEFAULT uuidv7()` are fine; in a query, generate the ID in Go instead.

| Command | What it does |
| --- | --- |
| `make up` / `make down` | start the whole stack with compose, building the image first / stop it, keeping the database |
| `make web` | build the frontend into `web/dist`, which the binary embeds |
| `make run` | frontend plus binary, then `migrate` and `serve` outside Docker; export `.env` first, as above |
| `make test` | Go tests with the race detector, then the frontend tests; each Go package's database tests share one Postgres in Docker, with a database of their own per test, and without Docker they are skipped (in CI they fail); the tests run the Postgres and Mailpit images that `compose.yaml` names |
| `make e2e` | builds its own image (`performance-reviews-e2e:local`) and runs the end-to-end tests against a throwaway stack (project `performance-reviews-e2e`, port 18080) with Mailpit and Dex, an identity provider with test users (`web/e2e/dex.yaml`, compose's `sso` profile), removed afterwards, with the stack's logs printed when a test fails; the development stack's image and database are never touched |
| `make lint` | `make actionlint` (the workflow files), `make check-versions` (the Node, Go and pnpm versions agree across files, and the Dockerfile pins its base images by digest), golangci-lint and oxlint |
| `make vuln` | govulncheck on the Go code (the weekly Audit workflow also checks the tools module) |
| `make generate` | regenerate the Go server code and the TypeScript client after editing `api/openapi.yaml`, and the query code after editing a migration or a query in `internal/database/queries/` (run `make web` once first) |
| `make build` | frontend plus a static binary in `bin/` |

The binary's commands are `migrate` (as `app_owner`), `serve` (as `app_api`, `app_auth` for passkey sign-ins and single sign-on, and `app_worker` for background jobs, once migrations have run), `admin setup-link`, `admin login-link <email>`, `admin revoke-sign-ins <email>` and `admin promote <email>` (as `app_owner`, recorded in the audit log), `healthcheck` (used by the image's health check, since the image has no shell) and `version`. `serve` and the admin commands need `APP_URL`. `serve` logs to stdout, in JSON, at the level `LOG_LEVEL` sets (debug, info, the default, warn or error); the other commands keep stdout for what they print, such as a link, and log to stderr. `serve` warns when the database's schema is newer than its own migrations, as after rolling back to an older release.

## Frontend conventions

- Every string the UI shows, screen-reader text included, comes from `web/src/i18n/locales/en/translation.json`; `t()` checks the keys at compile time.
- Colours come from theme tokens in `web/src/index.css`, never from palette classes such as `bg-green-600`: shadcn's tokens, plus `link` for link text and `success`, `warning`, `danger`, `highlight` and `inactive` for statuses, each with a `-foreground`, `-subtle` and `-subtle-foreground` variant. Text pairs meet WCAG's 4.5:1 and focus rings 3:1 in both themes; a few of the preset's values were adjusted for that, marked in the file.
- `web/src/components/ui` holds shadcn components, copied in and owned; changes to them are marked "Changed from shadcn".
- `*.test.ts` files test plain functions in Node; `*.test.tsx` files render components and routes in Chromium, in StrictMode, with the helpers in `web/src/test/`. `web/src/test/a11y.test.tsx` runs axe-core (WCAG 2.2 A and AA and axe's best practices) on every screen in both themes, so add new screens there. `web/e2e` holds the end-to-end tests.

## Project layout

```
api/                             OpenAPI contract
cmd/performance-reviews/         entry point and commands
deploy/postgres/                 database role setup script
internal/api/                    generated handlers and their implementation
internal/auth/                   tokens, sign-in links and codes, and the cookies
internal/clientip/               a request's client address behind trusted proxies
internal/config/                 settings from environment variables
internal/database/               connection pools, migrations, role checks and the per-request transaction helper
internal/database/databasetest/  a throwaway Postgres for tests, set up by the role script, one server per test package
internal/database/db/            generated query code (do not edit)
internal/database/queries/       SQL queries for sqlc
internal/httpserver/             routing, sessions, cross-origin checks, frontend serving, security headers, error responses, request logging
internal/jobs/                   background jobs on River, as app_worker
internal/mail/                   email over SMTP, and its texts
internal/oidc/                   single sign-on with an OpenID Connect provider, on go-oidc and x/oauth2
internal/oidc/fakeprovider/      an OpenID Connect provider for tests
internal/passkey/                WebAuthn ceremonies for passkeys, on go-webauthn
tools/                           separate module for sqlc and actionlint
web/                             React frontend, embedded into the binary
web/e2e/                         end-to-end tests (Playwright)
web/src/api/gen/                 generated TypeScript client (do not edit)
web/src/routes/                  pages, one file per route (TanStack Router)
```

## Licence

[AGPL-3.0-only](LICENSE). To contribute, see [CONTRIBUTING.md](CONTRIBUTING.md); to report a security issue, see [SECURITY.md](SECURITY.md).
