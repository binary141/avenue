<p align="center">
  <img src="src/assets/avenue-logo.png" alt="Avenue logo" width="120">
</p>

# Avenue

Avenue is a self-hosted file storage and sharing service. Teams and individuals upload, organize, and share files from a web app, and administrators manage who has access to the service. Everything runs on infrastructure you control: a Go API backed by PostgreSQL, with uploads stored on local disk.

## What you can do

**Store and organize files**
- Upload files, including large ones, in resumable chunks. Uploads are capped per file by `MAX_FILE_BYTE_SIZE`.
- Organize files in nested folders. Rename, move, and search by file name from the root or within a folder.
- Select several files at once to delete, restore, or move them.
- Download a single file or a set of files as a zip.
- Each user has a storage quota, set by an admin. Uploads that would take the user over their quota are refused, and the dashboard shows usage against it. A quota of `0` (the default) means no limit.

**Trash and recovery**
- Deleted files and folders go to the trash, where they can be restored.
- Items are permanently removed after the retention period (30 days by default), or sooner if you empty the trash or purge them.

**Share**
- Share a file or folder with specific users. Their access can be changed or revoked later, and a "Shared with me" view lists what others have shared with you.
- Create public share links for files and folders, with the ability to list and revoke them. Public link sharing is off by default and is enabled per deployment.
- Protect a file link with a password (4–128 characters). Each file link shows how many downloads it has had. Folder links don't support passwords yet.
- Edit a file link after creating it: change its expiry, add, replace, or remove its password. Folder links can't be edited yet.
- Folder links can allow uploads (`allow_upload`), with an optional per-file size cap (`max_file_size`, `0` for the server default). Anonymous uploads through a folder link are single-request uploads, and they count against the link owner's storage quota. The upload size and quota limits are applied together, so the smaller one wins.

**Accounts and security**
- Sign in with email and password, and manage active sessions (view them and sign out of individual or all other sessions).
- Reset a forgotten password by email. Admins can also send password reset emails to users.
- Self-registration is available if enabled; otherwise accounts are created by an administrator.
- Login and password-reset attempts are rate limited to slow down brute-force attempts.

**Administration**
- Admins can list and create users, edit a user's name, email, admin status, and storage quota, reset a user's password, and send password reset emails. The last remaining admin can't be demoted.
- Turn a user's sign-in off and back on. Turning it off also signs them out everywhere. An admin can't turn off their own sign-in.
- A seeded root admin account is created on first boot.
- A dashboard gives an overview of the account's files and storage.

## Running Avenue

### With Docker (development)

```sh
make up-d          # start the stack with docker compose
make up-d-build    # rebuild images and start
make down          # stop the stack
```

### Without Docker

Requires a running PostgreSQL database and the environment variables described below.

```sh
make run           # run the API directly (go run .)
```

### Production image

```sh
make build-image   # builds the frontend, then the production image (binary141/avenue:latest)
```

The production build embeds the compiled frontend in the API binary.

## Configuration

Configuration is entirely through environment variables. Defaults are shown below. `DB_USER`, `DB_PASSWORD`, `ROOT_USER_EMAIL`, and `ROOT_USER_PASSWORD` are required unless `APP_ENV=dev`, where development defaults are used. Do not run a non-development deployment with the development defaults.

### General

| Variable | Default | Description |
| --- | --- | --- |
| `APP_ENV` | `production` | Set to anything else (e.g. `dev`) to enable gin's debug logger and non-secure cookies. Only `production` marks session cookies `Secure` and puts gin in release mode. |
| `LOG_LEVEL` | `debug` | One of `debug`, `info`, `warn`, `error`. |
| `UPLOAD_DIR` | `./avenuectl/temp/` | Directory that uploaded files are stored under. The service will not start if it is not writable. |
| `ALLOWED_ORIGINS` | *(none)* | Comma separated CORS origins. When empty, CORS is disabled, which is fine when the API serves the UI itself. The first entry is also the fallback base URL for emailed links. |
| `PUBLIC_BASE_URL` | first `ALLOWED_ORIGINS` entry | Base URL used in password-reset and invite emails (e.g. `https://files.example.com`). Never taken from the request's Host header. If neither is set, no email links are sent. |
| `TRUSTED_PROXIES` | *(none)* | Comma separated IPs/CIDRs of reverse proxies whose `X-Forwarded-For` is trusted when determining the client IP. With none set, the header is ignored. |
| `COOKIE_DOMAIN` | *(empty)* | `Domain` attribute for session cookies. Leave unset to scope the cookie to the host that serves the response. |

### Database

| Variable | Default | Description |
| --- | --- | --- |
| `DB_HOST` | `localhost` | PostgreSQL host. |
| `DB_PORT` | `5432` | PostgreSQL port. |
| `DB_USER` | *(required)* | Defaults to `user` when `APP_ENV=dev`. |
| `DB_PASSWORD` | *(required)* | Defaults to `secret` when `APP_ENV=dev`. |
| `DB_DATABASE` | `avenue` | Database name. |
| `DB_SSLMODE` | `disable` | Postgres `sslmode` (e.g. `require`, `verify-full`). Use one of the secure modes for databases not on a trusted network. |

### Root admin

| Variable | Default | Description |
| --- | --- | --- |
| `ROOT_USER_EMAIL` | *(required)* | Defaults to `root@gmail.com` when `APP_ENV=dev`. The admin account is created on first boot if it does not exist. |
| `ROOT_USER_PASSWORD` | *(required)* | Defaults to `password` when `APP_ENV=dev`. |
| `ROOT_USER_RESET` | `false` | Set to `true` to reset the root user's password to `ROOT_USER_PASSWORD` on every boot. |

### Files and features

| Variable | Default | Description |
| --- | --- | --- |
| `MAX_FILE_BYTE_SIZE` | `209715200` (200 MiB) | Maximum upload size per file, in bytes. |
| `UPLOAD_CHUNK_SIZE` | `16777216` (16 MiB) | Chunk size advertised to clients for resumable uploads. |
| `REGISTRATION_ENABLED` | `false` | Allow public self-registration at `/register`. |
| `ENABLE_FILE_SHARING` | `false` | Enable public share links for files. |
| `ENABLE_FOLDER_SHARING` | `false` | Enable public share links for folders. |

### Rate limits

Each value is the number of attempts allowed in a fixed window. Values below `1` fall back to the default. Limits apply per API process.

| Variable | Default | Description |
| --- | --- | --- |
| `LOGIN_IP_MAX_ATTEMPTS` | `20` | Login attempts per client IP per minute. |
| `LOGIN_EMAIL_MAX_ATTEMPTS` | `5` | Login attempts per account per 15 minutes. |
| `FORGOT_PASSWORD_IP_MAX_ATTEMPTS` | `5` | Forgot-password requests per client IP per 15 minutes. |
| `FORGOT_PASSWORD_EMAIL_MAX_ATTEMPTS` | `3` | Forgot-password requests per account per hour. |

### Email (AWS SES)

Email is optional, but password resets and invites require it.

| Variable | Default | Description |
| --- | --- | --- |
| `SES_FROM` | *(empty)* | Required to send email. The `From` address for all outbound mail. |
| `AWS_REGION` | *(empty)* | Standard AWS SDK variable, required alongside SES credentials. |
| `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` | *(empty)* | Standard AWS SDK credentials. An IAM role also works. |
| `GLOBAL_EMAIL_TO` | *(empty)* | When set, overrides the `To` address on every outbound email. Useful for staging. |

### Background cleanup

| Variable | Default | Description |
| --- | --- | --- |
| `TRASH_RETENTION` | `720h` (30 days) | How long trashed items are kept before they are permanently deleted. |
| `TRASH_SWEEP_INTERVAL` | `5m` | How often the trash is checked for expired items. |
| `SESSION_SWEEP_INTERVAL` | `1h` | How often expired or revoked sessions are removed from the database. |
| `UPLOAD_SESSION_RETENTION` | `48h` | How long an unfinished chunked upload is kept before cleanup. |
| `UPLOAD_SESSION_SWEEP_INTERVAL` | `1h` | How often unfinished uploads are checked for cleanup. |

## Maintenance

### Re-sharding stored blobs

`cmd/reshard-blobs` is a one-off tool for installations that predate the sharded blob layout. It moves each file from the old `{createdBy}/{uuid}` path under `UPLOAD_DIR` to `{uuid[0:2]}/{uuid[2:4]}/{uuid}`, and backfills the stored checksum for files that don't have one. It is safe to re-run: files already at their sharded path are left in place, and files with a checksum are skipped.

```sh
make reshard-blobs-dry-run   # report what would change; touches nothing
make reshard-blobs           # move blobs and update the database
```

Stop the API before running it without the dry run. The running server expects blobs at their old paths until they're moved.

## Frontend

The web app is a Vue 3 and TypeScript single-page app built with Vite.

| Variable | Default | Description |
| --- | --- | --- |
| `VITE_APP_API_URL` | `http://localhost:8080/` | URL of the Avenue API the app talks to. |

```sh
npm install        # install dependencies
npm run dev        # start the dev server with hot reload
npm run build      # type-check and build for production
npm run lint       # lint with ESLint
```

## Development

```sh
make lint          # golangci-lint
make build-api     # build the API binary
make build-ui      # build the frontend
go test ./...      # unit tests (no database or server required)
```

Integration tests in `api-tests/` run against a live server. Start one with `docker compose up -d`, then run `go test ./api-tests/...`.
