# AI Business Desk

**English** · [简体中文](README.zh-CN.md)

AI Business Desk helps small service businesses handle customer inquiries, review replies and book appointments. The Go server embeds a Chinese-language web interface. PostgreSQL stores conversations, published reference material, review decisions and appointments. The core workflow runs with local rules and requires no model credentials.

“Can we book a family photo session on Saturday afternoon?” In the conversation below, the draft asks for a specific time. The appointment panel still shows no confirmed booking. Approving that question, sending it to the customer and reserving the time are three separate actions.

![A family portrait inquiry with a draft awaiting review and no confirmed appointment](docs/images/desk.webp)

The screenshots use synthetic customer records.

## Run locally

Install Go 1.23 or later. For a fresh database, start Docker with Compose and run the following in PowerShell from the repository root. The [Compose file](compose.yaml) starts PostgreSQL 17 on `127.0.0.1:55432`. The Go process runs on the host.

```powershell
$env:DESK_DB_PASSWORD = [guid]::NewGuid().ToString('N')
$env:DESK_OWNER_PASSWORD = [guid]::NewGuid().ToString('N')
$env:DESK_DATABASE_URL = "postgres://desk:$($env:DESK_DB_PASSWORD)@127.0.0.1:55432/desk?sslmode=disable"
docker compose up -d --wait db
$env:DESK_OWNER_PASSWORD
go run ./cmd/desk
```

Sign in to the [operator workbench](http://127.0.0.1:8080/desk) with the owner password printed just before startup. Keep this terminal private. The [customer service form](http://127.0.0.1:8080/) uses the same server.

**Restarting.** In the same shell, rerun `go run ./cmd/desk` while the database is running. Save the original database password before closing the shell. The `desk_data` volume retains it across restarts. Generating a new value for `DESK_DB_PASSWORD` will leave the connection string out of sync with that volume.

For an existing PostgreSQL instance, skip Compose and supply `DESK_DATABASE_URL` and `DESK_OWNER_PASSWORD` (at least 12 characters). The [server](cmd/desk/main.go) initializes the database schema at startup. Set `DESK_ADDR` to override the default `127.0.0.1:8080` listener. [Health](http://127.0.0.1:8080/healthz) checks the process and [readiness](http://127.0.0.1:8080/readyz) also checks the database.

## From inquiry to appointment

1. **Prepare the service information.** For a photography business, the [sample price list](examples/photographer/price-list.md) includes session length, price and eligibility. The [booking notes](examples/photographer/booking-notes.txt) cover file delivery and rescheduling. Review and publish the relevant material in the knowledge base. The sample solo rate is limited to weekday afternoons, so it cannot establish a Saturday family rate.
2. **Record the request.** Use the service form or enter the message under 客户咨询 → 录入客户咨询. Keep follow-up messages in the same conversation. If the customer changes the date before review, open the latest draft and check the new request.
3. **Review the reply.** The operator can approve a draft as written, edit it before approval or take over. The default setup has no outbound channel. Copying text or approving it gives no evidence of delivery. When replying outside the desk, record the send separately.
4. **Confirm the booking.** Once the customer agrees to a time, schedule the appointment. The server checks the whole service interval for overlaps. A conflict returns `slot_unavailable`, so choose another time. The customer table tracks booking status, communication preferences and follow-up progress separately.

![Customer records showing different stages of booking, follow-up and requests to stop contact](docs/images/grid.webp)

## What a review records

The review report counts each draft once per inquiry, including drafts that went to a human. It separates live and test records. An edited approval preserves both texts so the operator can see exactly what changed. The four decisions below illustrate how the report groups reviews.

![Draft report with two approvals as written, one edited approval and one handoff](docs/images/review.webp)

## Implementation

| Question | Code path |
| --- | --- |
| Where does a draft come from? | [Inquiry intake](internal/office/leads.go) records the request. [Reception rules](internal/reception) and [published references](internal/knowledge) supply the facts for the [reply](internal/office/reply.go). |
| What if another message arrives during review? | [`completeReplyReview`](internal/office/reply.go) locks the lead in a transaction and checks the draft ID, lead revision and current reply basis. A replaced draft returns `reply_changed`. A stale basis returns `reply_stale`. A draft routed to `handoff` requires human review. |
| What survives the next draft? | [Review statistics](internal/office/reply_usage.go) read the latest decision for each lead and draft ID from `office_lead_events`. The [inbox](internal/office/inbox.go) distinguishes `approved_unsent` from a [recorded send](internal/office/inbox_actions.go). |
| How is a slot reserved? | [Scheduling](internal/office/actions.go) checks other scheduled and completed appointments in the same test or live scope. Live bookings also respect [manual calendar entries](internal/office/calendar.go). Only a successful schedule action sets the appointment to `scheduled`. |

### Optional components

- Set `DESK_MODEL_BASE_URL` and `DESK_MODEL_NAME` to use an [OpenAI-compatible model](internal/model/client.go) for supported tasks. Set `DESK_MODEL_API_KEY` only when the endpoint requires it. The application enforces published pricing and booking rules.
- [Text-based PDF ingestion](internal/knowledge/pdf.go) requires Python 3 and `pypdf`. For [PNG and MP4 exports](internal/studio/media.go), configure FFmpeg and a CJK font via `DESK_FFMPEG` and `DESK_CJK_FONT`.

## Verification and limits

```sh
go test ./...
go vet ./...
go run ./cmd/intake-replay
go test ./internal/office -run 'TestPhotoConsultations|TestStyleChoiceAndHandoffBoundary|TestLightingIsNotRescheduling' -count=1 -v
```

The [intake replay](cmd/intake-replay/main.go) checks the route and missing fields against [JSON cases](evals/intake-cases.json). The [photography tests](internal/office/photo_replay_test.go) check each turn, including changes to who will be photographed and requests to stop contact. The [evaluation notes](evals/photo-consultation/README.md) distinguish held-out questions from cases used to fix the implementation. These simulated results cannot estimate production reply quality.

To include database integration tests, set `OFFICE_TEST_DATABASE_URL` to a **disposable PostgreSQL database** before running `go test ./... -count=1`. These tests write records. Keep the application database separate.
