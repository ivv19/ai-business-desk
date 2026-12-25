# AI 数字员工

[English](README.md) · **简体中文**

[本机启动](#本机启动) · [接待流程](#从客户咨询到确认预约) · [资料导入](#服务页与知识库) · [回复与预约](#会话与排期) · [跟进与导出](#客户跟进与导出) · [图文制作](#制作图文) · [技术栈](#技术栈) · [验证](#验证和范围)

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

## 服务页与知识库

**设置服务。** 在「服务与发布」填写服务名称、说明、适用人群、交付内容、时长和费用。时长以分钟为单位，允许 5 至 480 分钟。点「保存草稿」后，可与右侧「当前公开版本」逐项对照。核对完毕再点「发布已保存草稿」，通过「查看服务页」确认客户看到的内容。暂停接单时可以选择「撤回服务」。

**导入依据。** 在「知识库」中每次上传一个文件，核对提取结果和出处，修正有问题的条目后再确认发布。选择文件格式时可参考下表。

| 资料类型 | 输入要求 | 如何核对 |
| --- | --- | --- |
| [套餐表格](examples/photographer/price-list.xlsx) | `.xlsx`，上限 512 KiB，最多 12 个工作表。表头可用「编号、名称、价格(元)、适用条件、说明」。 | 检查价格和适用条件是否来自同一行。隐藏的工作表会被跳过。 |
| [价目表](examples/photographer/price-list.md)或[预约须知](examples/photographer/booking-notes.txt) | UTF-8 编码的 `.md` 或 `.txt`，上限 128 KiB。套餐和须知分行填写，各字段用竖线分隔。 | 用编号定位条目，逐项确认金额、人数、服务范围和例外情况。 |
| [文字型须知](examples/photographer/booking-notes.pdf) | `.pdf`，上限 2 MiB、12 页。使用可选中文字的单列排版。扫描件需先转成文本。 | 对照页码核实条款。更新原 PDF 时沿用文件名，避免不同文档中的同一编号出现互相矛盾的条款。 |

例如，示例须知里有一条 `须知 | raw-photos | 原片交付 | 交付经筛选的 JPEG 基础调色照片，不提供 RAW 文件。`。发布后，在「查询已发布政策」输入 `raw-photos`，点「查询依据」查看条款。客户问“原片全给吗”时，需要分别核对交付范围和文件格式。

## 会话与排期

### 在会话里处理回复

选中一条咨询，可以同时查看消息、助手草稿和客户进度。展开「查看回复依据」核对引用的资料。若已改过回复，展开「查看助手原稿和依据」可对比原文。下面几种状态需要不同的处理方式。

| 工作台提示 | 操作 | 结果与注意事项 |
| --- | --- | --- |
| 助手草稿 · 待你审核 | 对照最新消息核实人数、地点、报价和时间，按需修改后批准。 | 批准稿进入待发送状态。客户补充需求时，请重新核对最新版本。 |
| 已批准 · 未发出 | 在原渠道回复并登记发出。已接入微信客服的会话，可按界面提示提交发送。 | 已记录发出表示店主登记了操作。微信客服已受理表示渠道接受了请求，均不代表客户已读。 |
| 需要你接手 | 点「我来接手」处理例外需求，例如临时改期。处理完后，可点「恢复助手协作」。 | 接手期间暂停助手协作。记录客户提出的新条件后，再决定如何推进。 |
| 发送结果待核实 | 先到微信客服核对原会话。 | 回执不明确时，直接重发可能让客户收到两次相同内容。 |

### 安排预约和自定日程

在日历里点「新建日程」，按北京时间填写起止时间。外出勘景、设备维护等无法接单的时段，勾选「占用预约档期」。只用作提醒时可取消勾选。标题和备注仅在工作台显示。

例如，勘景占用 15:00 至 16:00。若一场拍摄从 14:30 开始、持续 60 分钟，结束时间是 15:30，与勘景重叠 30 分钟。即使开始时仍有空位，也要换一个能容纳整场拍摄的时间，再与客户确认。

## 客户跟进与导出

**检查待跟进事项。** 展开「跟进工具」中的「待跟进客户」，点「检查并生成跟进建议」，也可以设置每天的检查时间。建议附带触发原因和原始沟通记录，店主核实后在原渠道处理。

| 条件 | 何时出现建议 |
| --- | --- |
| 客户约定回访 | 已记录约定时间，到期后可生成建议。后续收到新的客户回复时，以最新沟通为准。 |
| 已报价未回复 | 以实际登记的报价发出时间为准，满 48 小时且不超过 14 天，期间未收到新回复。仅批准了报价草稿不会开始计时。 |
| 暂不跟进 | 已停止联系、已预约、已交付、人工接手中或有当前待审核回复的客户会被排除。测试记录也不参与正式跟进。 |

**整理客户表。** 在「客户档案」按预约状态、预约意向或跟进进度筛选。常用的筛选组合可以保存为表格，客户状态变化后成员会自动更新。移除表格会保留客户档案。需要交接时点「导出 Excel」，下载当前筛选条件下的 `.xlsx` 文件。导出文件包含客户资料，分享前请核对接收人和必要字段。

## 制作图文

在「内容工作台」点「做图文」。选择素材和图文目的，按「放素材」「挑参考」「看样板」依次操作。检查封面和内页，可调整取景区域、编辑发布文案，再点「保存并下载」。

单页输出 PNG，多页输出 ZIP，内含按顺序编号的图片和 `发布文案.txt`。在「历史版本」可以重新下载已确认的版本。只保存为草稿的版本需先确认。下载后由经营者决定在哪个渠道使用。

## 审核记录怎么统计

“草稿复盘”按咨询和草稿编号去重，正式记录与测试记录分开统计。修改后批准的回复会同时保留原稿和批准稿，方便核对具体改动。下图中的四条草稿有两条原样批准、一条修改后批准、一条转人工。

![草稿复盘中显示三类审核结果和最近一次修改前后的文字](docs/images/review.webp)

## 技术栈

服务端的直接依赖版本见 [go.mod](go.mod)。[Compose 配置](compose.yaml)只负责数据库，网页和 API 随 Go 进程启动。

| 模块 | 使用的技术 | 具体职责 |
| --- | --- | --- |
| 网页与交互 | HTML、CSS、原生 JavaScript、Fetch API | [工作台](cmd/desk/web/desk.html)组织表单和列表，[会话面板](cmd/desk/web/inbox.js)处理审核状态及操作反馈，[客户表](cmd/desk/web/customers.js)维护筛选条件和下载请求。 |
| HTTP 服务 | Go 1.23、`net/http`、`html/template`、`go:embed` | [启动入口](cmd/desk/main.go)把静态资源编入程序，提供网页、接口和健康检查。运行工作台无需另启前端构建服务。 |
| 业务数据 | PostgreSQL 17、pgx v5.7.6、pgxpool | [数据库结构](internal/office/schema.go)定义咨询和事件记录。审核时用事务锁定会话，[跟进查询](internal/office/followup_drafts.go)按事件时间判断哪些客户符合条件。 |
| 表格与文档 | Excelize v2.9.1、可选 Python 3 和 pypdf | [表格解析](internal/knowledge/xlsx.go)检查工作表和列，[PDF 提取](internal/knowledge/pdf_extract.py)保留页码，[客户导出](internal/office/customer_records_xlsx.go)生成 Excel 文件。 |
| 接待与模型 | Go 规则、JSON 契约、可选的 OpenAI 兼容 HTTP 接口 | [接待规则](internal/reception)判断咨询内容和待补充信息。[模型客户端](internal/model/client.go)提取结构化意图，失败时可回到本地规则。输入输出定义见 [contracts](contracts)。 |
| 图文与媒体 | Canvas、Blob、`golang.org/x/image` v0.25.0、可选 FFmpeg | [前端排版](cmd/desk/web/graphic-render.js)负责画面合成，[下载模块](cmd/desk/web/graphic-export.js)打包图片和文案，服务端[素材读取](internal/graphicdraft/assets.go)支持 WebP。 |

## 关键实现

| 问题 | 代码与处理逻辑 |
| --- | --- |
| 草稿依据什么生成？ | [咨询入口](internal/office/leads.go)保存需求。[拟稿逻辑](internal/office/reply.go)结合[接待规则](internal/reception)和[已发布资料](internal/knowledge)组织回复。 |
| 审核时客户又发来消息怎么办？ | [`completeReplyReview`](internal/office/reply.go) 在数据库事务中锁定咨询，核对草稿编号、咨询版本与拟稿依据。草稿被替换时返回 `reply_changed`，依据过期时返回 `reply_stale`。标记为 `handoff` 的草稿需要人工处理。 |
| 新草稿覆盖旧稿后如何复盘？ | [审核统计](internal/office/reply_usage.go)从 `office_lead_events` 中取每条咨询下每份草稿的最近一次决定。[收件箱](internal/office/inbox.go)将已批准待发送的 `approved_unsent` 与[已登记发送](internal/office/inbox_actions.go)分开记录。 |
| 怎样判断时段是否可约？ | [预约逻辑](internal/office/actions.go)检查同类数据中已预约和已完成的时段，测试预约与正式预约分开。正式预约还会检查[手动日程](internal/office/calendar.go)。排期成功后，预约状态才变为 `scheduled`。 |

### 按需配置

- 设置 `DESK_MODEL_BASE_URL` 和 `DESK_MODEL_NAME`，可为支持的任务接入 [OpenAI 兼容模型](internal/model/client.go)。接口需要鉴权时才设置 `DESK_MODEL_API_KEY`。对外报价与预约仍由业务规则约束。
- [PDF 文字解析](internal/knowledge/pdf.go)需要 Python 3 和 `pypdf`。[服务端渲染 PNG 和 MP4](internal/studio/media.go)需要 FFmpeg 和中文字体，可通过 `DESK_FFMPEG` 和 `DESK_CJK_FONT` 指定路径。浏览器内的图文下载使用独立的前端导出模块。

## 验证和范围

```sh
go test ./...
go vet ./...
go run ./cmd/intake-replay
go test ./internal/office -run 'TestPhotoConsultations|TestStyleChoiceAndHandoffBoundary|TestLightingIsNotRescheduling' -count=1 -v
```

[接待回放程序](cmd/intake-replay/main.go)逐条核对 [JSON 用例](evals/intake-cases.json)中的处理路径与缺失字段。[摄影咨询测试](internal/office/photo_replay_test.go)逐轮检查拍摄对象变更、客户要求停止联系等情形。[评估记录](evals/photo-consultation/README.md)区分了首次留出测试和参与修复后的回归测试。模拟结果不能用于估计真实业务中的回复质量。

如需运行数据库集成测试，先将 `OFFICE_TEST_DATABASE_URL` 指向**可丢弃的独立 PostgreSQL 测试库**，再执行 `go test ./... -count=1`。测试会写入记录，请与业务数据库分开。
