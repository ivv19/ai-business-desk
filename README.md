# AI Business Desk

**English** · [简体中文](README.zh-CN.md)

[Setup](#run-locally) · [Booking workflow](#from-inquiry-to-appointment) · [Import](#services-and-knowledge-base) · [Inbox](#conversations-and-scheduling) · [Follow-up](#customer-follow-up-and-export) · [Graphics](#create-a-graphic-post) · [Stack](#technology-stack) · [Verification](#verification-and-limits)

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

## Services and knowledge base

**Set up a service.** Open 服务与发布 and enter a name, description, intended audience, deliverables, duration and price. The duration field accepts 5 to 480 minutes. Click 保存草稿 to save your edits and compare them with 当前公开版本. Click 发布已保存草稿 when ready, then 查看服务页 to check the customer view. Use 撤回服务 to take the offer offline.

**Import reference material.** Upload one file at a time under 知识库. Review the extracted entries against their sources and correct any issues before confirming publication.

| Source | Input requirements | What to check |
| --- | --- | --- |
| [Price workbook](examples/photographer/price-list.xlsx) | `.xlsx`, up to 512 KiB and 12 sheets. A supported header row is 编号, 名称, 价格(元), 适用条件, 说明. | Check that the price and eligibility conditions come from the same row. The importer skips hidden sheets. |
| [Price list](examples/photographer/price-list.md) or [booking notes](examples/photographer/booking-notes.txt) | UTF-8 `.md` or `.txt`, up to 128 KiB. Use one line per package or policy with vertical bars between fields. | Look up each entry by ID. Verify amounts, group size, service area and exceptions. |
| [Text-based policy document](examples/photographer/booking-notes.pdf) | `.pdf`, up to 2 MiB and 12 pages. Use selectable text in a single column. Transcribe scanned pages first. | Check each item against its page number. Reuse the original filename when revising a PDF to avoid conflicting versions of the same policy ID across files. |

For example, the sample notes contain `须知 | raw-photos | 原片交付 | 交付经筛选的 JPEG 基础调色照片，不提供 RAW 文件。` After publication, open 查询已发布政策, enter `raw-photos` and click 查询依据. If a customer asks for all originals, check both which photos are included and the file format. The sample offers selected, color-corrected JPEGs and excludes RAW files.

## Conversations and scheduling

### Review a reply

Select an inquiry to see its messages, draft and business status together. Expand 查看回复依据 to inspect the references. After an edit, use 查看助手原稿和依据 to compare the original text and its sources.

| Workbench label | Action | How to interpret the result |
| --- | --- | --- |
| 助手草稿 · 待你审核 | Check group size, location, price and time against the latest message. Edit if needed and approve. | The reply now awaits sending. If the customer adds details, review the latest draft again. |
| 已批准 · 未发出 | Reply in the original channel and record the send. For linked WeChat Customer Service conversations, use the send action when available. | A manual entry records the operator's action. WeChat acceptance confirms that the channel accepted the request. Neither confirms that the customer read it. |
| 需要你接手 | Use 我来接手 to handle exceptions such as a last-minute change of date. Click 恢复助手协作 when finished. | Assistance pauses during takeover. Record new conditions before deciding how to proceed. |
| 发送结果待核实 | Check the original conversation in WeChat Customer Service. | An immediate retry after an uncertain response could deliver the same reply twice. |

### Block time on the calendar

Choose 新建日程 and enter the start and end in Beijing time. Leave 占用预约档期 checked to block customer appointments during activities such as a location visit or equipment maintenance. Clear it for a reminder. The event title and notes stay in the operator workbench.

For example, a location visit blocks 15:00 to 16:00. A 60-minute session starting at 14:30 would end at 15:30, overlapping the visit by 30 minutes. Find a slot that fits the entire session before confirming it with the customer.

## Customer follow-up and export

**Check for follow-ups.** In 跟进工具, expand 待跟进客户 and click 检查并生成跟进建议 or set a daily check time. Each suggestion includes the reason and supporting record. Review the evidence and handle the conversation in its original channel.

| Trigger | When a suggestion is eligible |
| --- | --- |
| Requested callback | The recorded callback time has arrived. A later customer reply takes precedence over the original request. |
| Unanswered quote | The recorded send occurred at least 48 hours and at most 14 days ago, with no subsequent customer reply. Approving a draft alone does not start this clock. |
| Excluded conversations | A stop-contact request, a scheduled or completed appointment, a paused assistant or a pending reply for the current inquiry revision excludes the record. The scan also excludes test inquiries. |

**Organize customer records.** In 客户档案, filter by appointment status, booking intent or follow-up progress. Save a frequently used filter combination as a table. Its membership updates with customer status. Removing the table preserves the underlying records. Click 导出 Excel to download the current filtered results as an `.xlsx` file. Check the recipients and necessary columns before sharing any customer data.

## Create a graphic post

Open 内容工作台 and click 做图文. Select source material and a goal, then follow 放素材, 挑参考 and 看样板 to add assets, choose a reference and review the layout. Check the cover and inner pages, adjust each crop and edit the caption before clicking 保存并下载.

A single page downloads as a PNG. A multi-page post downloads as a ZIP containing numbered images and `发布文案.txt`. Open 历史版本 to download a previously confirmed version. A draft needs confirmation before download. The operator chooses where to publish the resulting files.

## What a review records

The review report counts each draft once per inquiry, including drafts that went to a human. It separates live and test records. An edited approval preserves both texts so the operator can see exactly what changed. The four decisions below illustrate how the report groups reviews.

![Draft report with two approvals as written, one edited approval and one handoff](docs/images/review.webp)

## Technology stack

[go.mod](go.mod) pins the direct Go dependencies. [Compose](compose.yaml) runs the database. The Go process serves the pages and API together.

| Component | Technology | Responsibilities |
| --- | --- | --- |
| Browser interface | HTML, CSS, vanilla JavaScript, Fetch API | The [workbench](cmd/desk/web/desk.html) contains forms and lists. The [inbox](cmd/desk/web/inbox.js) handles review actions and feedback. The [customer table](cmd/desk/web/customers.js) manages filters and downloads. |
| HTTP service | Go 1.23, `net/http`, `html/template`, `go:embed` | The [entry point](cmd/desk/main.go) bundles static files, serves pages and registers API routes and health checks. The workbench runs without a separate frontend build server. |
| Business records | PostgreSQL 17, pgx v5.7.6, pgxpool | The [schema](internal/office/schema.go) defines inquiries and events. Review transactions lock the inquiry. The [follow-up query](internal/office/followup_drafts.go) compares event times to identify eligible conversations. |
| Documents and spreadsheets | Excelize v2.9.1, optional Python 3 and pypdf | The [workbook importer](internal/knowledge/xlsx.go) validates sheets and columns. [PDF extraction](internal/knowledge/pdf_extract.py) retains page numbers. [Customer export](internal/office/customer_records_xlsx.go) generates Excel files. |
| Intake and models | Go rules, JSON contracts, optional OpenAI-compatible HTTP endpoint | [Reception rules](internal/reception) identify the request and missing details. The [model client](internal/model/client.go) extracts structured intent with a local rules fallback. See the [data contracts](contracts). |
| Graphics and media | Canvas, Blob, `golang.org/x/image` v0.25.0, optional FFmpeg | The [browser renderer](cmd/desk/web/graphic-render.js) composes pages. The [exporter](cmd/desk/web/graphic-export.js) packages images and text. The [asset reader](internal/graphicdraft/assets.go) supports WebP. |

## Implementation

| Question | Code path |
| --- | --- |
| Where does a draft come from? | [Inquiry intake](internal/office/leads.go) records the request. [Reception rules](internal/reception) and [published references](internal/knowledge) supply the facts for the [reply](internal/office/reply.go). |
| What if another message arrives during review? | [`completeReplyReview`](internal/office/reply.go) locks the lead in a transaction and checks the draft ID, lead revision and current reply basis. A replaced draft returns `reply_changed`. A stale basis returns `reply_stale`. A draft routed to `handoff` requires human review. |
| What survives the next draft? | [Review statistics](internal/office/reply_usage.go) read the latest decision for each lead and draft ID from `office_lead_events`. The [inbox](internal/office/inbox.go) distinguishes `approved_unsent` from a [recorded send](internal/office/inbox_actions.go). |
| How is a slot reserved? | [Scheduling](internal/office/actions.go) checks other scheduled and completed appointments in the same test or live scope. Live bookings also respect [manual calendar entries](internal/office/calendar.go). Only a successful schedule action sets the appointment to `scheduled`. |

### Optional components

- Set `DESK_MODEL_BASE_URL` and `DESK_MODEL_NAME` to use an [OpenAI-compatible model](internal/model/client.go) for supported tasks. Set `DESK_MODEL_API_KEY` only when the endpoint requires it. The application enforces published pricing and booking rules.
- [Text-based PDF ingestion](internal/knowledge/pdf.go) requires Python 3 and `pypdf`. For [server-side PNG and MP4 rendering](internal/studio/media.go), configure FFmpeg and a CJK font via `DESK_FFMPEG` and `DESK_CJK_FONT`. Browser downloads of graphic posts use the separate frontend exporter.

## Verification and limits

```sh
go test ./...
go vet ./...
go run ./cmd/intake-replay
go test ./internal/office -run 'TestPhotoConsultations|TestStyleChoiceAndHandoffBoundary|TestLightingIsNotRescheduling' -count=1 -v
```

The [intake replay](cmd/intake-replay/main.go) checks the route and missing fields against [JSON cases](evals/intake-cases.json). The [photography tests](internal/office/photo_replay_test.go) check each turn, including changes to who will be photographed and requests to stop contact. The [evaluation notes](evals/photo-consultation/README.md) distinguish held-out questions from cases used to fix the implementation. These simulated results cannot estimate production reply quality.

To include database integration tests, set `OFFICE_TEST_DATABASE_URL` to a **disposable PostgreSQL database** before running `go test ./... -count=1`. These tests write records. Keep the application database separate.
