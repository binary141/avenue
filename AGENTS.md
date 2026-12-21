# AGENTS.md

This file contains essential information to help agents navigate and work effectively in this repository.

## Project Overview
A Go (gin) backend with a Vue 3 + TypeScript frontend, deployed with Docker. The backend handles file management with user authentication, sharing, and database operations. The repo is flat: Go code and the Vue app both live at the repository root.

## Development Commands
- `make up-d` - Start the development environment with docker compose
- `make up-d-build` - Start with build (rebuilds images; uses `Dockerfile.local` and the `live-dev` stage by default)
- `make down` - Stop the development environment
- `make run` - Run the Go backend directly without Docker (`go run .`). No `prod` tag, so the frontend is not embedded and only the API is served (use `npm run dev` for the UI)
- `make lint` - Run linter (golangci-lint)
- `make build-api` - Build the Go API binary
- `make build-api-prod` - Build the Go API binary with the `prod` tag (embeds the built frontend)
- `make build-ui` - Build the frontend

## Environment Variables
Defaults below are the ones in code. `README.md` has the full table with descriptions.

### Backend
- `APP_ENV` - `production` (default) or anything else (e.g. `dev`) for debug mode and non-secure cookies. Only `production` marks session cookies `Secure` (`COOKIESECURE`), and `dev` is the only value that allows default DB credentials
- `LOG_LEVEL` - `debug` (default), `info`, `warn`, `error`
- `COOKIE_DOMAIN` - `Domain` attribute for session cookies (default: unset)
- `UPLOAD_DIR` - Directory where uploaded files are stored (default: `./avenuectl/temp/`)
- `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_DATABASE` - Database connection (defaults: `localhost`, `5432`, -, -, `avenue`). `DB_USER` and `DB_PASSWORD` are required unless `APP_ENV=dev`, where they default to `user` and `secret`
- `DB_SSLMODE` - Postgres `sslmode` (default: `disable`; use `require` or `verify-full` off a trusted network)
- `ROOT_USER_EMAIL`, `ROOT_USER_PASSWORD` - Admin account credentials; required unless `APP_ENV=dev`, where they default to `root@gmail.com` and `password`
- `ROOT_USER_RESET` - `true` resets the root user's password to `ROOT_USER_PASSWORD` on boot (default: unset)
- `MAX_FILE_BYTE_SIZE` - Maximum upload size per file (default: 209715200, 200 MiB)
- `UPLOAD_CHUNK_SIZE` - Chunk size in bytes advertised to clients for chunked uploads (default: 16777216, 16 MiB)
- `REGISTRATION_ENABLED` - Enable public self-registration (default: false)
- `ALLOWED_ORIGINS` - Comma separated CORS origins (empty disables CORS)
- `TRUSTED_PROXIES` - Comma separated IPs/CIDRs of reverse proxies whose `X-Forwarded-For` is trusted for client IPs (default: none)
- `PUBLIC_BASE_URL` - Trusted base URL for emailed reset/invite links (falls back to the first `ALLOWED_ORIGINS` entry)
- `ENABLE_FILE_SHARING`, `ENABLE_FOLDER_SHARING` - Enable share links for files/folders (default: false)
- `SES_FROM`, `AWS_REGION` (plus standard AWS credentials) - Outbound email via SES; `SES_FROM` is required to send
- `GLOBAL_EMAIL_TO` - Overrides the `To` address of every outbound email (staging aid)
- `TRASH_RETENTION` (`720h`), `TRASH_SWEEP_INTERVAL` (`5m`), `SESSION_SWEEP_INTERVAL` (`1h`), `UPLOAD_SESSION_RETENTION` (`48h`), `UPLOAD_SESSION_SWEEP_INTERVAL` (`1h`) - Sweeper settings (Go durations)
- `AUDIT_RETENTION_DAYS` - Days to keep audit events (positive whole number). Unset keeps them indefinitely

### Frontend
- `VITE_APP_API_URL` - API URL (default: http://localhost:8080/)

## Project Structure
Go module `github.com/binary141/avenue`, rooted at the repository root (one module, including `sdk/`, so the CLI can import it by version):
- `main.go` - Entry point; sets up database, migrations, handlers, sweepers, and server
- `handlers/` - gin HTTP handlers and route registration (`http.go`)
- `db/` - Database connection, SQL migrations, and model/query functions
- `shared/` - Shared utilities, env helpers, and constants
- `sdk/` - Typed Go client for the HTTP API (used by `api-tests/`)
- `sweeper/` - Background workers (trash, sessions, upload sessions)
- `email/` - Outbound email (AWS SES)
- `logger/` - slog-based logger
- `src/`, `public/`, `index.html`, `vite.config.ts` - Vue 3 frontend (Vite)
- `api-tests/` - Integration tests for backend API
- `docker-compose.yml`, `docker-compose.override.yml`, `Dockerfile`, `Dockerfile.local` - Dev/prod environments. `docker-compose.yml` is dev-only; the override (auto-loaded) adds the source mount for hot reload. `Dockerfile.local` has the `live-dev` hot-reload stage; `Dockerfile` builds the frontend and the `prod` binary

## Key Endpoints
Defined in `handlers/http.go`. Public (no session): `/ping`, `/login` (takes `clientType`: `web` by default, `mobile`, or `cli`), `/loginMeta`, `/register`, `/forgot-password`, `/reset-password`, share links under `/api/share/:token` and `/api/share/folder/:token/...`, and single-use download links at `/api/download/:token`. Sessions are only accepted from the `Authorization: Token <id>` header or the session cookie, never a URL query param. Personal access tokens (prefix `avt_`) use the same header, never a cookie, and are refused (403) on the credential routes behind `sessionRequired`.

Authenticated, under `/v1`:
- `/v1/file`, `/v1/file/:fileID`, `/v1/files/...` (zip, bulk-delete/restore/move) - Files
- `/v1/file/:fileID/download-link` - Issue a single-use download link (for clients without a cookie that must download by navigating to a URL)
- `/v1/upload/...` - Chunked upload sessions
- `/v1/folder`, `/v1/folder/list/:folderID` - Folders
- `GET /v1/files` - File search: name, extension, size and date filters across the drive or under a folder (`sdk.SearchFilesRequest` query params)
- `/v1/folder/files/:fileName`, `/v1/folder/:folderID/files/:fileName` - Deprecated search routes, kept for older clients: same matching as `/v1/files`, returned as one unpaged array (max 200)
- `/v1/ping` - Authenticated ping (`/ping` is the public one)
- `/v1/trash` - Trash list/empty
- `/v1/storage` - Storage breakdown (by type, by top-level folder, largest files)
- `/v1/file/:fileID/share`, `/v1/folder/:folderID/share`, `/v1/shares`, `/v1/*/user-shares`, `/v1/shared-with-me` - Sharing
- `/v1/users`, `/v1/user/...`, `/v1/logout`, `/v1/dashboard` - Users, sessions, dashboard
- `/v1/user/tokens`, `/v1/user/tokens/:tokenID` - Personal access tokens (list, create, revoke)

## Testing
- Unit tests: `go test ./...` (no database or server needed; `api-tests` skips itself when no server is reachable)
- API tests need a running server: `docker compose up -d`, then `go test ./api-tests/...`
- Run one API test: `go test -v -run TestName ./api-tests/` (a single file such as `auth_test.go` will not compile without the shared helpers)

## Build Process
- Backend built with Go; the version is set by the `go` directive in `go.mod`; `Dockerfile` and `Dockerfile.local` pin the same version in their `FROM` line, so update all three together
- Frontend built with Vite + Vue 3
- Production build uses "prod" build tag in Go

## Special Considerations
- The application requires an active PostgreSQL database to run
- File uploads are stored in the directory specified by `UPLOAD_DIR`
- The root admin user is created on first boot or can be reset with `ROOT_USER_RESET=true`
- Dev compose uses bind mounts for persistent storage: `./uploads` and `./db-data` (Postgres data at `./db-data/data`). The production image expects a volume at `/avenue/uploads`
