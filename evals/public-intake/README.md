# 公开咨询需求回放

`examples.json` 有 8 条中文训练示例。来源是 SIGDIAL 2024 论文作者发布的真实线上和线下购物对话，原仓使用 MIT 许可。每条以零基 `row_index` 指向固定版本的原始记录。保留必要的顾客需求，合并部分多轮问题，改写成工作台可接收的一条消息。`example_reply` 是为本项目写的示范回复。 [论文](https://aclanthology.org/2024.sigdial-1.25/) · [数据与许可](https://github.com/ygan/Chinese-Ambiguous-Reference/tree/3fe3a42233571914ee4a5ccaec3f3af97966d9c9)

`holdout.json` 有 9 条离线评测。这些问题来自 Stack Exchange 官方 API 可查的公开第一人称求助，覆盖预约晚到、改期、前一段已订后段未定、取消窗口冲突、退款、可疑邮件、照片使用权限、撤回公开同意和履约争议。只取需求结构，自行编写适合产品的中文输入。原文、公开回答和发帖人信息不随数据集分发。 [API 文档](https://api.stackexchange.com/docs/questions-by-ids) · [许可说明](https://stackoverflow.com/help/licensing)

`validation.json` 用来自四条不同公开求助的样本做追加验收。覆盖跨日入住、代付核实、宠物洗护规则和提前退房。选题和标注独立进行，规则作者冻结这轮修正之前没有看到样本文字。

`blind-dec13.json` 有 11 条新增盲测。其中 8 条根据香港消费者委员会发布的中文投诉实录改写，3 条根据 Stack Exchange 的第一人称消费者求助改写。每条指向一篇未在先前数据集出现的独立原文。消费投诉实录为机构记录的真实个案，测试输入为自行编写的顾客消息。筛选时保留预约改期、当前问题与历史信息的区分、资格与收费条件、身份核实和履约争议。 [香港消费者委员会投诉实录](https://www.consumer.org.hk/sc/complaints-and-services/complaint-record) · [Stack Exchange API](https://api.stackexchange.com/docs/questions-by-ids)

各集都可逐条核对出处。训练语料与评测集按来源分开，案例互不重复。原文只作为需求的出处，日期、条件和门店资料可以由评测作者重新设定，合成成分写在 `source.note` 里。仓库不保存私人预约、订单号码、账号、姓名、联系方式或原始聊天记录。测试事实只可用于本集回放，生产回复从当前经营者已核实的资料取值。训练采用示例、提示和规则调校。可选模型抽取使用 `example-care-voucher-thursday` 和 `example-print-size-price` 来演示分类和保留已知字段。

| 字段 | 含义 |
|---|---|
| `message` | 去标识后重新编写的顾客咨询 |
| `source` | 公开来源链接、类型、语言及改写说明。零基行号只用于中文语料来源 |
| `facts` | 用于建立已发布业务资料的合成夹具，空数组表示没有可引用资料 |
| `example_reply` | 项目编写的参考回复，仅出现在示例集 |
| `expected.route` | 预期处理路径，包括直接答复、待补信息、待确认与人工核实 |
| `expected.contains` 和 `expected.excludes` | 回复文字的必须包含项和禁止包含项 |
| `expected.missing_fields` | 可核对的待补字段。省略时不约束，空数组要求无缺项 |
| `expected.reference_keys` | 预期引用的夹具 `id`。空数组要求无资料出处 |

`go test ./internal/office -run TestPublicReceptionReplay -count=1 -v` 从项目目录逐条回放，检查两个正式接待入口。

这些样本用于检查行为。样本来源和本地回放均无法衡量真实店铺接待准确率、获客回复率或预约成交率。
