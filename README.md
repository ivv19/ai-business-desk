# AI Business Desk

[简体中文](README.zh-CN.md)

A Go and PostgreSQL workbench for inquiry intake, reply review, and scheduling.

## Run locally

Install Go 1.23 or later and make PostgreSQL available. The supplied Compose file starts PostgreSQL 17 and binds it to loopback. These PowerShell commands run from the repository root and require a running Docker engine with Compose.

```powershell
$env:DESK_DB_PASSWORD = [guid]::NewGuid().ToString('N')
$env:DESK_OWNER_PASSWORD = [guid]::NewGuid().ToString('N')
$env:DESK_DATABASE_URL = "postgres://desk:$($env:DESK_DB_PASSWORD)@127.0.0.1:55432/desk?sslmode=disable"
docker compose up -d --wait db
go run ./cmd/desk
```

Open [the operator workbench](http://127.0.0.1:8080/desk) and sign in using the value of `DESK_OWNER_PASSWORD`. The [service form](http://127.0.0.1:8080/) shares the same server.

Keep the same database password when reusing a Compose volume. `DESK_ADDR` overrides the default `127.0.0.1:8080` listener. `GET /healthz` checks the running process. `GET /readyz` also checks the database.

## Architecture

- [cmd/desk](cmd/desk) serves the loopback HTTP application and embeds the web UI.
- [internal/office](internal/office), [internal/reception](internal/reception), and [internal/knowledge](internal/knowledge) manage inquiries, reply decisions, and published sources.
- PostgreSQL stores workflow state, versioned references, approvals, and appointment records. Business rules govern published pricing and booking state.
- `DESK_MODEL_BASE_URL` and `DESK_MODEL_NAME` enable an OpenAI-compatible model for supported tasks. Set `DESK_MODEL_API_KEY` only when the endpoint requires it. The baseline uses local rules and needs no model credentials.
- Text-based PDF ingestion requires Python 3 with `pypdf`. Content export to PNG or MP4 requires FFmpeg and a CJK font. These are optional for the inquiry workflow.

## Verification and limits

```sh
go test ./...
go vet ./...
go run ./cmd/intake-replay
```

Database integration tests require `OFFICE_TEST_DATABASE_URL` pointing to a disposable PostgreSQL database. The tests write records. [Photo consultation evaluation](evals/photo-consultation/README.md) documents synthetic cases and separates regression checks from holdout evaluation.

The basic setup does not configure outbound messaging. Copying or approving a draft does not establish channel delivery. The included evaluations measure simulated workflows and provide no production reliability estimate.
