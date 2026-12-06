# backend

## ENV

Defaults are shown below. `DB_USER`, `DB_PASSWORD`, `ROOT_USER_EMAIL` and `ROOT_USER_PASSWORD` are the exception: they are required unless `APP_ENV=dev`.

### App

| Variable | Default | Description |
| --- | --- | --- |
| `APP_ENV` | `production` | Set to anything else (e.g. `dev`) to enable gin's debug logger and non-secure cookies. Only `production` marks session cookies `Secure` (`COOKIESECURE`) and puts gin in release mode. |
| `LOG_LEVEL` | `debug` | One of `debug`, `info`, `warn`, `error`. |
| `ALLOWED_ORIGINS` | *(none)* | Comma separated CORS origins. When empty, CORS is disabled (fine when the UI is served by the API itself). The first entry is also the fallback base URL for emailed links. |
| `PUBLIC_BASE_URL` | first `ALLOWED_ORIGINS` entry | Trusted base URL used in password-reset and invite emails (e.g. `https://files.example.com`). Never taken from the request's Host header. If neither is set, no email links are sent. |
| `TRUSTED_PROXIES` | *(none)* | Comma separated IPs/CIDRs of reverse proxies whose `X-Forwarded-For` is trusted when determining the client IP (login rate limiting, session metadata). With none set, the header is ignored. |
| `COOKIE_DOMAIN` | *(empty)* | `Domain` attribute for the session cookies. Leave unset to scope the cookie to whatever host serves the response. |
| `UPLOAD_DIR` | `./avenuectl/temp/` | Root directory (jailed) that uploaded file blobs are stored under. |

### Database

| Variable | Default | Description |
| --- | --- | --- |
| `DB_HOST` | `localhost` | |
| `DB_PORT` | `5432` | |
| `DB_USER` | *(required)* | Required unless `APP_ENV=dev`, where it defaults to `user`. |
| `DB_PASSWORD` | *(required)* | Required unless `APP_ENV=dev`, where it defaults to `secret`. |
| `DB_DATABASE` | `avenue` | |
| `DB_SSLMODE` | `disable` | Postgres `sslmode` (e.g. `require`, `verify-full`) for databases not on a trusted network. |

### Root user seeding

| Variable | Default | Description |
| --- | --- | --- |
| `ROOT_USER_EMAIL` | *(required)* | Required unless `APP_ENV=dev`, where it defaults to `root@gmail.com`. Email for the seeded admin account, created on first boot if it doesn't exist. |
| `ROOT_USER_PASSWORD` | *(required)* | Required unless `APP_ENV=dev`, where it defaults to `password`. Password for the seeded admin account. |
| `ROOT_USER_RESET` | `false` | Set to `true` to reset the root user's password to `ROOT_USER_PASSWORD` on every boot. |

### Files & sharing

| Variable | Default | Description |
| --- | --- | --- |
| `MAX_FILE_BYTE_SIZE` | `209715200` (200 MiB) | Max upload size per file, in bytes. |
| `UPLOAD_CHUNK_SIZE` | `16777216` (16 MiB) | Chunk size in bytes advertised to clients for chunked uploads. |
| `REGISTRATION_ENABLED` | `false` | Allows public self-registration via `/register` when `true`. |
| `ENABLE_FILE_SHARING` | `false` | Enables public share-link endpoints/routes for files. |
| `ENABLE_FOLDER_SHARING` | `false` | Enables public share-link endpoints/routes for folders. |

### Rate limits

Attempts allowed per window; the windows themselves are fixed. Values below `1` fall back to the default. Limits are per process.

| Variable | Default | Description |
| --- | --- | --- |
| `LOGIN_IP_MAX_ATTEMPTS` | `20` | Login attempts per client IP per minute. |
| `LOGIN_EMAIL_MAX_ATTEMPTS` | `5` | Login attempts per account per 15 minutes. |
| `FORGOT_PASSWORD_IP_MAX_ATTEMPTS` | `5` | Forgot-password requests per client IP per 15 minutes. |
| `FORGOT_PASSWORD_EMAIL_MAX_ATTEMPTS` | `3` | Forgot-password requests per account per hour. |

### Email (AWS SES)

| Variable | Default | Description |
| --- | --- | --- |
| `SES_FROM` | *(empty)* | Required to send email. The `From` address used for all outbound mail (password resets, etc). |
| `AWS_REGION` | | Standard AWS SDK env var, required alongside SES credentials. |
| `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` | | Standard AWS SDK credentials (or use an IAM role). |
| `GLOBAL_EMAIL_TO` | *(empty)* | When set, overrides the `To` address on every outbound email (useful for staging). |

### Sweepers

| Variable | Default | Description |
| --- | --- | --- |
| `TRASH_RETENTION` | `720h` (30 days) | How long an item sits in the trash before being permanently deleted. |
| `TRASH_SWEEP_INTERVAL` | `5m` | How often the trash sweeper runs. |
| `SESSION_SWEEP_INTERVAL` | `1h` | How often expired/invalidated sessions are purged from the database. |
| `UPLOAD_SESSION_RETENTION` | `48h` | How long an unfinished chunked-upload session is kept before being cleaned up. |
| `UPLOAD_SESSION_SWEEP_INTERVAL` | `1h` | How often the upload-session sweeper runs. |

# frontend

## ENV
```sh
VITE_APP_API_URL="http://localhost:8080/"
```

This template should help get you started developing with Vue 3 in Vite.

## Recommended IDE Setup

[VS Code](https://code.visualstudio.com/) + [Vue (Official)](https://marketplace.visualstudio.com/items?itemName=Vue.volar) (and disable Vetur).

## Recommended Browser Setup

- Chromium-based browsers (Chrome, Edge, Brave, etc.):
  - [Vue.js devtools](https://chromewebstore.google.com/detail/vuejs-devtools/nhdogjmejiglipccpnnnanhbledajbpd) 
  - [Turn on Custom Object Formatter in Chrome DevTools](http://bit.ly/object-formatters)
- Firefox:
  - [Vue.js devtools](https://addons.mozilla.org/en-US/firefox/addon/vue-js-devtools/)
  - [Turn on Custom Object Formatter in Firefox DevTools](https://fxdx.dev/firefox-devtools-custom-object-formatters/)

## Type Support for `.vue` Imports in TS

TypeScript cannot handle type information for `.vue` imports by default, so we replace the `tsc` CLI with `vue-tsc` for type checking. In editors, we need [Volar](https://marketplace.visualstudio.com/items?itemName=Vue.volar) to make the TypeScript language service aware of `.vue` types.

## Customize configuration

See [Vite Configuration Reference](https://vite.dev/config/).

## Project Setup

```sh
npm install
```

### Compile and Hot-Reload for Development

```sh
npm run dev
```

### Type-Check, Compile and Minify for Production

```sh
npm run build
```

### Lint with [ESLint](https://eslint.org/)

```sh
npm run lint
```
