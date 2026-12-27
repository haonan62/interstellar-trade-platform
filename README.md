# Interstellar Trade Platform

A full-stack proof-of-concept for delayed inter-colony digital trade: colonies hold accounts and ledgers, and trade with each other asynchronously through signed envelopes (offer → acceptance → settlement) carried in relay bundles. There is no global real-time consensus.

> **Status:** a hardened POC, not a finished production system. Read [docs/production-readiness.md](docs/production-readiness.md) for what is done and the remaining risks (notably: all colonies share one process/database and private keys are stored in plaintext).

## What it includes

- Go backend (REST), two storage backends: a JSON file (development) and PostgreSQL (deployment)
- Session auth (HttpOnly cookie for the UI, bearer token for scripts), roles `super_admin`, `colony_admin`, `trader`, `relay_operator`
- Account lockout, optional TOTP MFA (required for admins on request), password reset, user deactivation, audit log
- Colony-local balances and hash-chained ledgers, signed envelopes, async relay export/import
- Trade state machine with expiry, cancel and refund; mint caps and optional dual control
- Stock: asset types per colony and what each user holds of them; goods are locked when offered and change hands together with the payment
- React 19 + Material UI console (routing, role-aware navigation, light/dark theme, dual-control approvals, MFA enrolment)
- Prometheus metrics, JSON logs, health/readiness probes

## Project layout

```text
backend/
  cmd/itp-server/     entrypoint: flags, wiring, graceful shutdown
  internal/domain/    data model, trade state machine, errors, signing/hashing, passwords, TOTP (no internal deps)
  internal/storage/   Store: JSON file backend + PostgreSQL backend; migrations/ = embedded SQL schema
  internal/service/   use cases (auth, admin, trades, relay, approvals, views); enforces authorization
  internal/httpapi/   REST handlers and middleware (sessions/CSRF, CORS, security headers, limits, logs, metrics, audit)
  test/integration/   cross-layer test suite (file store, or PostgreSQL with TEST_DATABASE_URL)
frontend/src/
  app/                App (providers, routes), theme, navigation
  api/                HTTP client, one function per endpoint, React Query hooks
  auth/               session provider, role helpers
  components/         shared UI (layout shell, DataTable, dialogs, chips, empty states)
  features/<area>/    one folder per screen: dashboard, trades, accounts, ledger, relay, approvals, colonies, users, settings, auth
  lib/                formatting and domain constants
deploy/             nginx.conf, nginx-http-bootstrap.conf, RUNBOOK.md
docs/               design docs per phase, production-readiness checklist
scripts/            demo.sh, pg_backup.sh, pg_restore_drill.sh, nginx_check.sh, smoke_security.sh, sign-example.mjs
Dockerfile          multi-stage build (frontend, backend, FROM scratch runtime)
compose.yml         API container (JSON-file store)
compose.postgres.yml  overlay: adds PostgreSQL and points the API at it
.env.example        configuration template
```

## Local development

### Prerequisites

| Tool | Version | Notes |
|---|---|---|
| Go | 1.26.12+ | matches `backend/go.mod` |
| Node.js | 20.19+ (22 recommended, see `frontend/.nvmrc`) | Vite 7 does not run on older Node |
| Docker | optional | only for PostgreSQL tests, image builds, `nginx -t` |

Common tasks are wrapped in the root `Makefile`: `make help` lists them (`dev-backend`, `dev-frontend`, `lint`, `test`, `check`, `build`, `run`, `image`).

### 1. Run the backend

```bash
cd backend
BOOTSTRAP_TOKEN=dev-token go run ./cmd/itp-server -addr :8080 -data ./data/state.json   # or: make dev-backend
```

- State is stored in `backend/data/state.json` (git-ignored). Delete it to start from scratch.
- `BOOTSTRAP_TOKEN` is the one-time secret for creating the first admin. If you omit it, the server generates one and prints it in the start-up log (`bootstrap_token`).
- Logs are JSON; set `LOG_LEVEL=debug` for more.

### 2. Run the frontend

```bash
cd frontend
npm install
npm run dev          # http://localhost:5173  (or: make dev-frontend)
```

The Vite dev server proxies `/api` to `http://localhost:8080`, so the browser stays on one origin (no CORS setup needed; CORS is closed by default). On the first visit, the UI asks for the bootstrap token and creates the first administrator.

### 3. Try the whole flow without the UI

```bash
BOOTSTRAP_TOKEN=dev-token ./scripts/demo.sh     # needs a fresh state file and `python` on PATH
```

It bootstraps an admin, creates Earth and Mars, trusts them mutually, creates users, mints funds and runs a full trade through export/import.

### Local PostgreSQL (optional)

```bash
docker run -d --name itp-pg -e POSTGRES_PASSWORD=itp -e POSTGRES_DB=itp -p 5432:5432 postgres:17-alpine
cd backend
BOOTSTRAP_TOKEN=dev-token go run ./cmd/itp-server -addr :8080 \
  -database-url 'postgres://postgres:itp@localhost:5432/itp?sslmode=disable'
```

Migrations are applied automatically at start-up. Move an existing JSON state into an empty database once with `--migrate-state-from ./data/state.json` (same flags plus `-database-url`; the process exits when done).

### Tests and checks

```bash
cd backend
gofmt -l .                      # must print nothing
go vet ./...
go test -race -count=1 ./...    # file store

# same suite against a real PostgreSQL (extra PG-only tests run too)
TEST_DATABASE_URL='postgres://postgres:itp@localhost:5432/itp?sslmode=disable' go test -race -count=1 ./...

cd ../frontend
npm run lint
npm test                        # vitest
npm run build
```

`make check` runs the backend and frontend lint and tests in one go.

Other checks: `./scripts/nginx_check.sh` (validates the nginx configs with `nginx -t` in Docker) and `go run golang.org/x/vuln/cmd/govulncheck@latest ./...`. CI (`.github/workflows/ci.yml`) runs all of these plus the frontend lint/tests/build, `npm audit` and an image scan.

## Configuration

Environment variables (or the equivalent flags; see `go run ./cmd/itp-server -h`). Copy `.env.example` to `.env` for Docker Compose.

| Variable | Default | Purpose |
|---|---|---|
| `BOOTSTRAP_TOKEN` | generated and logged once | one-time secret for creating the first admin (`X-Bootstrap-Token` header) |
| `CORS_ORIGINS` | empty = none allowed | comma-separated origins allowed cross-origin. Leave empty for the bundled UI (same origin) |
| `KEY_ENCRYPTION_KEY` | empty = plain text, with a warning | 32 bytes in base64; encrypts the signing keys in the data and in backups. Losing it makes the data unusable |
| `KEY_ENCRYPTION_KEY_PREVIOUS` | empty | the old key, while changing it |
| `REQUIRE_ADMIN_MFA` | `false` | `true`: admins must enrol TOTP before using the API |
| `DATABASE_URL` | unset = JSON file store | PostgreSQL connection URL |
| `METRICS_ADDR` | disabled | e.g. `:9090` serves `/metrics` on a separate listener; never expose it publicly |
| `INTEGRITY_INTERVAL` | `1h` | how often all ledgers and money totals are re-verified (also at start-up); `0` disables it |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `POSTGRES_PASSWORD` | required with `compose.postgres.yml` | database password |

Flags without an environment variable: `-addr` (`:8080`), `-data` (state file path), `-static` (directory of built frontend files to serve), `-version`.

## Build

```bash
docker build --build-arg VERSION=$(git describe --always) -t interstellar-trade:latest .
# or: make image   /   docker compose build
```

The multi-stage `Dockerfile` builds the React app (Node 22), compiles a static Go binary (Go 1.26), and produces a `FROM scratch` image that contains only the binary, CA certificates and the frontend assets. It runs as non-root user `65532`, and base images are pinned by digest (Dependabot proposes updates). `frontend/package-lock.json` must be committed because the build uses `npm ci`. The frontend stage runs lint and unit tests, and `VERSION` is stamped into the binary (logged at start-up, printed by `--version`). Fonts are bundled, so the CSP allows no third-party origins.

The Go server serves both the API and the built UI on port 8080.

## Deploy

Target: one Linux VM, Docker Compose, nginx on the host for TLS. The step-by-step procedure (VM preparation, certificates, first login, backups, monitoring, user administration, troubleshooting) is in **[deploy/RUNBOOK.md](deploy/RUNBOOK.md)**. In short:

```bash
git clone <repo> && cd interstellar-trade-platform
cp .env.example .env
$EDITOR .env          # BOOTSTRAP_TOKEN (openssl rand -base64 24), POSTGRES_PASSWORD, ...
```

**With PostgreSQL (recommended):**

```bash
docker compose -f compose.yml -f compose.postgres.yml up -d --build
```

**With the JSON file store (simple, single instance, global write lock):**

```bash
docker compose up -d --build
```

Then:

1. Check health: `docker compose ps` (the container reports `healthy`) and `curl http://127.0.0.1:8080/api/v1/readyz`.
2. Put nginx in front: install `deploy/nginx-http-bootstrap.conf`, obtain a certificate with certbot, then switch to `deploy/nginx.conf` (RUNBOOK sections 3 and 4). The API port is bound to `127.0.0.1` only and must not be opened to the internet.
3. Open the site, create the first admin with the bootstrap token, enrol MFA, then set `REQUIRE_ADMIN_MFA=true` in `.env` and run `docker compose up -d` again.
4. Schedule backups (PostgreSQL: `scripts/pg_backup.sh`, verify with `scripts/pg_restore_drill.sh`; see RUNBOOK and `docs/phase3-design.md`).

Updating: `git pull && docker compose [-f compose.yml -f compose.postgres.yml] up -d --build`. Data lives in named volumes (`pg-data`, `trade-data`) and survives rebuilds. `docker compose down -v` deletes them.

## API surface

All paths are under `/api/v1`. Authenticated calls use the session cookie (UI) or `Authorization: Bearer <token>`.

```text
Health        GET  /healthz   GET /readyz
Bootstrap     GET  /bootstrap                      POST /auth/bootstrap   (X-Bootstrap-Token)
Auth          POST /auth/login  /auth/logout       GET  /auth/me
              POST /auth/password                  POST /auth/reset-password
              POST /auth/mfa/enroll  /auth/mfa/confirm
Integrity     GET  /integrity
Overview      GET  /dashboard  /colonies  /accounts  /trades  /trades/{id}  /ledger?colony_id=&limit=&before_seq=
Colonies      POST /colonies   /colonies/{id}/trust   /colonies/{id}/trust/revoke   /colonies/{id}/policy
              POST /colonies/{id}/key/replace | /key/retire-old   /colonies/{id}/trust/confirm-key
              POST /colonies/{id}/credit-limit       (a new trust link needs credit_limit too)
              POST /colonies/{id}/payments           (the creditor records what a peer paid)
              POST /colonies/{id}/statement          (tell a peer what this colony has recorded)
              GET  /colonies/{id}/delivery           (messages not confirmed yet)
              GET  /colonies/{id}/held               POST /colonies/{id}/held/{envelope}/retry | /discard
Users         GET  /users      POST /users
              POST /users/{id}/active  /users/{id}/roles  /users/{id}/reset-password  /users/{id}/mfa/reset
Money         POST /accounts/mint
Stock         GET  /stock      POST /stock/add  /stock/remove  /stock/assign   /colonies/{id}/assets
Trades        POST /trades/offers  /trades/{id}/accept  /trades/{id}/cancel  /trades/{id}/force-refund
Approvals     GET  /approvals      POST /approvals/{id}/approve  /approvals/{id}/reject
Relay         POST /relay/export   /relay/import
              GET  /relay/bundles?colony_id=         GET  /relay/bundles/{id}   (for a peer restored from a backup)
```

## Documentation

- [deploy/RUNBOOK.md](deploy/RUNBOOK.md): deployment and operations
- [docs/phase1-design.md](docs/phase1-design.md): trade rules, expiry/refund, ledger conservation
- [docs/colony-separation-design.md](docs/colony-separation-design.md): how colonies stay independent: trade records, messages, decisions
- [docs/signing-keys-design.md](docs/signing-keys-design.md): what signatures prove, signed texts, signing on the user's device
- [docs/economy-design.md](docs/economy-design.md): credit limits, payments and statements between colonies, stock and trading it
- [docs/phase3-design.md](docs/phase3-design.md): PostgreSQL, HA, backups and restore drill
- [docs/phase4-design.md](docs/phase4-design.md): security hardening
- [docs/phase5-design.md](docs/phase5-design.md): deployment and observability
- [docs/production-readiness.md](docs/production-readiness.md): checklist and remaining risks

## Notes

- This is a POC: colonies are simulated inside one process and one database, the server signs on behalf of users until they add a signing device, private keys are stored unencrypted unless `KEY_ENCRYPTION_KEY` is set, and MFA secrets always are. Do not use real value.
- The system is intentionally asynchronous; light-delay latency is a design assumption.

