# Development

Requires Go 1.26+, Node 24+ and Docker (for Postgres).

```sh
# Postgres for development
docker run -d --name clockwork-pg -e POSTGRES_PASSWORD=dev -e POSTGRES_DB=clockwork -p 5432:5432 postgres:17-alpine

# API server on :8080
export CLOCKWORK_DATABASE_URL="postgres://postgres:dev@localhost:5432/clockwork?sslmode=disable"
export CLOCKWORK_ADMIN_TOKEN="dev-token-0123456789"
export CLOCKWORK_LOG_FORMAT=text
go run ./cmd/clockwork

# UI on :5173, proxying /api to :8080
cd web && npm install && npm run dev
```

Migrations run automatically at startup. They live in `internal/store/migrations` and are embedded in the binary. The design is described in [Architecture](../reference/architecture).

## Tests

```sh
go test ./...                       # unit + HTTP tests (no database needed)

# Postgres integration tests (uses and truncates the given database).
# -p 1: several packages share the database, so they must not run in parallel.
CLOCKWORK_TEST_DATABASE_URL="postgres://postgres:dev@localhost:5432/clockwork_test?sslmode=disable" go test -p 1 ./...

cd web && npm test && npm run build # UI unit tests, typecheck, production build
```

CI runs all of this on every push (`.github/workflows/ci.yml`), with the race detector, against Postgres. It fails if statement coverage of `internal/` drops below 70%. A failing test's lines show as annotations on the run page.

The race detector needs cgo. On a machine without a C toolchain, run the suite in a Linux container against the same Postgres:

```sh
docker run --rm -v "$PWD:/src:ro" -w /src -e GOFLAGS=-buildvcs=false \
  -e CLOCKWORK_TEST_DATABASE_URL="postgres://postgres:dev@host.docker.internal:5432/clockwork_test?sslmode=disable" \
  golang:1.26 go test -race -p 1 ./...
```

## Releasing

1. Move the entries under `## [Unreleased]` in `CHANGELOG.md` into a new `## [x.y.z] - YYYY-MM-DD` section, update the links at the bottom, and merge that to `main`.
2. Tag the commit and push the tag: `git tag -a vx.y.z -m "Clockwork x.y.z" && git push origin vx.y.z`.
3. `.github/workflows/release.yml` then publishes the Docker image `ghcr.io/farhan-hilmy/clockwork` (`x.y.z`, `x.y` and `latest`, for amd64 and arm64), and a GitHub Release with `clockwork-mcp` binaries, checksums and that version's changelog section. It fails if the changelog has no section for the version.

## This documentation

The site is built with [VitePress](https://vitepress.dev) from `docs/`, and published to GitHub Pages from `main`.

```sh
cd docs
npm install
npm run dev     # http://localhost:5173/Clockwork/
npm run build   # what CI runs; fails on a dead link
```

[Endpoints](../reference/endpoints) is generated from `internal/httpapi/openapi.json` on every build, so change the OpenAPI document, not the generated page. When you add or change an endpoint, update the OpenAPI document in the same change.
