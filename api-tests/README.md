# api-tests

Black-box integration tests for the Avenue HTTP API. They exercise a real,
running server (and real database) over the network using `sdk.Client` —
the same typed client any other Go caller of the API would use — rather than
calling handler/db functions directly in-process.

## Running

Bring up a server to test against:

```sh
docker compose up -d
```

Then run the tests:

```sh
go test ./api-tests/... -v
```

If no server is reachable at the configured base URL, every test skips
itself (rather than failing), so `go test ./...` stays safe to run in
environments without a server up.

## What's covered

- **auth_test.go**, **users_auth_test.go** - login/logout, bad credentials,
  dashboard, registration, profile, password, sessions, admin user management.
- **folder_test.go** - folder create/rename/trash/restore lifecycle, default
  name sorting of listings.
- **file_test.go**, **files_extra_test.go** - file upload/rename/move/trash/
  restore/purge, search, zip download, and edge cases.
- **bulk_test.go** - bulk delete + bulk restore of a folder and a file together.
- **conflict_test.go** - name conflicts: `keep_both`, `replace`, `skip` and `fail`
  for move and uploads, and refused duplicate names on create and rename.
- **upload_session_test.go**, **upload_session_extra_test.go** - chunked upload
  sessions (init, chunk, status, complete, cancel).
- **link_share_test.go** - public share links for files and folders.
- **user_share_test.go** - user-to-user shares and shared-with-me.
- **core_test.go** - public/unauthenticated route checks and core API behavior.
- **helpers_test.go** - shared helpers (`authedClient`, `uniqueName`, ...).

Run a single test with `go test -v -run TestName ./api-tests/`; single files
don't compile without the shared helpers.

Each test creates its own randomly-named folders/files (`uniqueName(...)`)
and cleans up after itself (trash + permanently purge), so tests are safe to
run repeatedly against a shared account without accumulating junk or
colliding with each other.

## Env vars

| Variable | Default | Description |
| --- | --- | --- |
| `AVENUE_TEST_BASE_URL` | `http://localhost:8080` | Base URL of the server under test. |
| `AVENUE_TEST_EMAIL` / `AVENUE_TEST_PASSWORD` | *(none)* | Credentials to log in with. If unset and the server has `REGISTRATION_ENABLED=true` (docker-compose's dev config does), tests instead register a fresh throwaway account per run. If unset and registration is disabled, tests fall back to `root@gmail.com` / `password`. These are the `APP_ENV=dev` root defaults, not the server's values: the test process does not read the server's `ROOT_USER_EMAIL`/`ROOT_USER_PASSWORD`. Set these variables to match a non-dev server, such as compose's `admin@example.com` / `password`. |
| `AVENUE_TEST_ADMIN_EMAIL` / `AVENUE_TEST_ADMIN_PASSWORD` | `root@gmail.com` / `password` | Admin account for the tests that need one. |

## Adding tests

Use `authedClient(t)` to get a logged-in `*sdk.Client` and its auth header,
and `uniqueName(prefix)` to name anything you create so it can't collide with
other test runs or pre-existing data in the account. Clean up what you create
(trash + purge for folders/files) so repeated runs don't pile up state.
