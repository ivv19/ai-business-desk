# AI 数字员工

[English](README.md)

面向小商家的接待工作台，支持登记咨询、生成与审核回复草稿、记录预约。

## 本机启动

安装 Go 1.23 或以上版本，并准备 PostgreSQL。仓库的 Compose 配置可在回环地址启动 PostgreSQL 17。请先启动 Docker 引擎，然后在仓库根目录运行以下 PowerShell 命令。

```powershell
$env:DESK_DB_PASSWORD = [guid]::NewGuid().ToString('N')
$env:DESK_OWNER_PASSWORD = [guid]::NewGuid().ToString('N')
$env:DESK_DATABASE_URL = "postgres://desk:$($env:DESK_DB_PASSWORD)@127.0.0.1:55432/desk?sslmode=disable"
docker compose up -d --wait db
go run ./cmd/desk
```

打开[工作台](http://127.0.0.1:8080/desk)，用 `DESK_OWNER_PASSWORD` 的值登录。[服务表单](http://127.0.0.1:8080/)使用同一个 HTTP 服务。

复用已有数据库卷时，请沿用原数据库口令。可用 `DESK_ADDR` 修改默认监听地址 `127.0.0.1:8080`。`GET /healthz` 检查进程，`GET /readyz` 同时检查数据库。

## 技术栈与结构

- [cmd/desk](cmd/desk) 提供 Go HTTP 服务，内嵌网页工作台。
- [internal/office](internal/office)、[internal/reception](internal/reception) 和 [internal/knowledge](internal/knowledge) 负责咨询状态、回复判断及发布资料。
- PostgreSQL 保存业务状态、引用版本、审批及预约记录。对外报价和预约由业务规则处理。
- 可用 `DESK_MODEL_BASE_URL` 和 `DESK_MODEL_NAME` 接入 OpenAI 兼容模型。接口需要鉴权时才设置 `DESK_MODEL_API_KEY`。基础流程使用本地规则，可以无模型凭据运行。
- PDF 文字解析需 Python 3 和 `pypdf`。PNG、MP4 内容导出需 FFmpeg 和中文字体。接待主流程不依赖这些工具。

## 验证和范围

```sh
go test ./...
go vet ./...
go run ./cmd/intake-replay
```

PostgreSQL 集成测试会写入数据。请将 `OFFICE_TEST_DATABASE_URL` 指向独立的测试数据库。[摄影咨询评估](evals/photo-consultation/README.md) 记录合成案例，并区分回归检查和留出测试。

基础配置未连接外部发送渠道。批准或复制草稿后，仍需核对渠道实际发送和送达状态。现有评估来自模拟流程，不能用来估计生产环境的回复质量。
