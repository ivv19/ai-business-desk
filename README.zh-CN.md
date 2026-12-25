# AI 数字员工

[English](README.md) · **简体中文**

AI 数字员工让小商家在同一个工作台里登记咨询、审核回复和安排预约。Go 服务内嵌中文网页，PostgreSQL 保存会话、已发布的资料版本、审核决定和预约记录。基础流程使用本地规则，无需配置模型或密钥。

“我想拍亲子写真，请问周六下午有没有档期？”下图中，助手在草稿里追问具体时间，右边的预约栏仍然显示“还没有确认预约”。店主批准这条回复、把消息发给客户、为客户留出拍摄时间，分别对应三次操作。

![亲子写真咨询中，助手草稿等待审核，预约尚未确认](docs/images/desk.webp)

文中截图均使用模拟客户资料。

## 本机启动

安装 Go 1.23 或以上版本。首次创建数据库时，启动带 Compose 的 Docker，在仓库根目录运行以下 PowerShell 命令。[Compose 配置](compose.yaml)将 PostgreSQL 17 绑定到本机 `127.0.0.1:55432`，Go 服务直接在宿主机上运行。

```powershell
$env:DESK_DB_PASSWORD = [guid]::NewGuid().ToString('N')
$env:DESK_OWNER_PASSWORD = [guid]::NewGuid().ToString('N')
$env:DESK_DATABASE_URL = "postgres://desk:$($env:DESK_DB_PASSWORD)@127.0.0.1:55432/desk?sslmode=disable"
docker compose up -d --wait db
$env:DESK_OWNER_PASSWORD
go run ./cmd/desk
```

打开[工作台](http://127.0.0.1:8080/desk)，用启动前终端显示的 `DESK_OWNER_PASSWORD` 登录。请勿分享含口令的终端画面。客户填写的[服务表单](http://127.0.0.1:8080/)使用同一个 HTTP 服务。

**再次启动时**，如果数据库仍在运行，在同一个终端执行 `go run ./cmd/desk` 即可。关闭终端前请妥善保存原数据库口令。已有的 `desk_data` 数据卷会沿用原口令，重新随机生成 `DESK_DB_PASSWORD` 会导致连接失败。

已有 PostgreSQL 时可以跳过 Compose，直接设置 `DESK_DATABASE_URL` 和至少 12 个字符的 `DESK_OWNER_PASSWORD`。[服务启动时](cmd/desk/main.go)会初始化数据库表。可用 `DESK_ADDR` 修改默认监听地址 `127.0.0.1:8080`。[进程检查](http://127.0.0.1:8080/healthz)用于确认服务是否运行，[就绪检查](http://127.0.0.1:8080/readyz)还会检查数据库连接。

## 从客户咨询到确认预约

1. **整理服务资料。** 以摄影工作室为例，[套餐价目表](examples/photographer/price-list.md)列出拍摄时长、价格和适用条件，[预约须知](examples/photographer/booking-notes.txt)说明原片交付与改期规则。先在知识库核对并发布适用资料。示例中的单人外景套餐限工作日下午，周六亲子写真不能直接套用这个价格。
2. **录入客户需求。** 客户可以自己填写服务表单，店主也可以在“客户咨询”中选择“录入客户咨询”。后续消息记在同一会话里。如果审核时客户又改了日期，先打开最新草稿核对需求。
3. **审核并回复。** 店主可以原样批准、改好再批准，或转交人工。默认配置未连接外部发送渠道。批准或复制草稿都无法证明客户已经收到消息。在其他渠道回复后，可以单独登记发送记录。
4. **确认拍摄时间。** 与客户敲定时间后再登记预约。系统按完整服务时长检查冲突。如果返回 `slot_unavailable`，需要另选时间。客户档案分别展示预约状态、沟通偏好和跟进进度。

![客户档案中分别记录预约状态、沟通偏好、复约意向及跟进进度](docs/images/grid.webp)

## 审核记录怎么统计

“草稿复盘”按咨询和草稿编号去重，正式记录与测试记录分开统计。修改后批准的回复会同时保留原稿和批准稿，方便核对具体改动。下图中的四条草稿有两条原样批准、一条修改后批准、一条转人工。

![草稿复盘中显示三类审核结果和最近一次修改前后的文字](docs/images/review.webp)

## 关键实现

| 问题 | 代码与处理逻辑 |
| --- | --- |
| 草稿依据什么生成？ | [咨询入口](internal/office/leads.go)保存需求。[拟稿逻辑](internal/office/reply.go)结合[接待规则](internal/reception)和[已发布资料](internal/knowledge)组织回复。 |
| 审核时客户又发来消息怎么办？ | [`completeReplyReview`](internal/office/reply.go) 在数据库事务中锁定咨询，核对草稿编号、咨询版本与拟稿依据。草稿被替换时返回 `reply_changed`，依据过期时返回 `reply_stale`。标记为 `handoff` 的草稿需要人工处理。 |
| 新草稿覆盖旧稿后如何复盘？ | [审核统计](internal/office/reply_usage.go)从 `office_lead_events` 中取每条咨询下每份草稿的最近一次决定。[收件箱](internal/office/inbox.go)将已批准待发送的 `approved_unsent` 与[已登记发送](internal/office/inbox_actions.go)分开记录。 |
| 怎样判断时段是否可约？ | [预约逻辑](internal/office/actions.go)检查同类数据中已预约和已完成的时段，测试预约与正式预约分开。正式预约还会检查[手动日程](internal/office/calendar.go)。排期成功后，预约状态才变为 `scheduled`。 |

### 按需配置

- 设置 `DESK_MODEL_BASE_URL` 和 `DESK_MODEL_NAME`，可为支持的任务接入 [OpenAI 兼容模型](internal/model/client.go)。接口需要鉴权时才设置 `DESK_MODEL_API_KEY`。对外报价与预约仍由业务规则约束。
- [PDF 文字解析](internal/knowledge/pdf.go)需要 Python 3 和 `pypdf`。[导出 PNG 和 MP4](internal/studio/media.go)需要 FFmpeg 和中文字体，可通过 `DESK_FFMPEG` 和 `DESK_CJK_FONT` 指定路径。

## 验证和范围

```sh
go test ./...
go vet ./...
go run ./cmd/intake-replay
go test ./internal/office -run 'TestPhotoConsultations|TestStyleChoiceAndHandoffBoundary|TestLightingIsNotRescheduling' -count=1 -v
```

[接待回放程序](cmd/intake-replay/main.go)逐条核对 [JSON 用例](evals/intake-cases.json)中的处理路径与缺失字段。[摄影咨询测试](internal/office/photo_replay_test.go)逐轮检查拍摄对象变更、客户要求停止联系等情形。[评估记录](evals/photo-consultation/README.md)区分了首次留出测试和参与修复后的回归测试。模拟结果不能用于估计真实业务中的回复质量。

如需运行数据库集成测试，先将 `OFFICE_TEST_DATABASE_URL` 指向**可丢弃的独立 PostgreSQL 测试库**，再执行 `go test ./... -count=1`。测试会写入记录，请与业务数据库分开。
