# 主动获客与跟进的公开回复证据

数据汇总了 7 份公开来源。2026 年 12 月 11 日核对了原帖、应答、原作者回复和供应商案例页面。案例采用中文事实摘要。回放只保存流程和条件。 [案例与回放数据](cases.json)

## 公开邀请之后发生了什么

| 场景 | 可直接核实的结果 | 外推边界 |
|---|---|---|
| 创意工作室邀请自由职业者联系 | 应答者回帖表示已联系。需求方公开确认收到并表示会回复。 | 私下联系的具体话术、后续回复及成交未知。 [需求帖](https://news.ycombinator.com/item?id=8120428) · [应答](https://news.ycombinator.com/item?id=8121236) · [原作者回复](https://news.ycombinator.com/item?id=8121436) |
| 项目方征集 UX 自由职业者 | 应答者在原帖问项目在哪个平台。需求方后来明确答复为 Web。 | 原帖明确排除代理机构。一条需求澄清有回复，实际服务匹配、合作和总触达量未知。 [需求帖](https://news.ycombinator.com/item?id=22227753) · [应答](https://news.ycombinator.com/item?id=22227782) · [原作者回复](https://news.ycombinator.com/item?id=22264807) |

两条都来自当时专门用于招聘自由职业者的讨论串，当前只作历史回放。回放“当时允许联系”给定了服务匹配和渠道许可条件。实际获客逐条核对最新的需求状态、适配和渠道规则。 [2014 年讨论串规则](https://news.ycombinator.com/item?id=8120079) · [2020 年讨论串规则](https://news.ycombinator.com/item?id=22225313)

## 已有咨询和客户之后发生了什么

| 场景 | 经营者公开报告 | 口径 |
|---|---|---|
| 摄影表单后的跟进 | ABM Photography 从打电话改为短信，客户开始回复，也会在白天通过短信讨论价格。 | 供应商发布的访谈，无回复人数或分母。 [Text Request 案例](https://www.textrequest.com/case-studies/abm-photography) |
| 健身意向者跟进 | Allegiate Fitness 给此前购买或留下联系信息的人发短问题，收到回复就把联系人移到已联系阶段。 | 供应商发布的访谈，无回复数或分母。案例有多周触达，单次策略效果未知。 [Salesmsg 案例](https://www.salesmessage.com/blog/hubspot-case-study-allegiate-fitness) |
| 学习意向跟进 | Nexford University 加入短信后，负责人报告实际有意向学习者直接回短信。 | 供应商发布的访谈，无回复人数或分母。 [Sakari 案例](https://sakari.io/case-studies/nexford-university) |
| 来电和预约沟通 | Mountaineer HVAC 用短信承接未接来电和预约，经营者报告客户会在下班后回复。 | 供应商发布的访谈，无该流程单独的回复计数。 [Podium 案例](https://www.podium.com/customer-stories/mountaineer-hvac) |
| 已有客户保养提醒 | HVAC 经营者报告发送 1,320 条提醒短信，41 人回复。 | 约为每发送 100 条有 3.1 人回复。独立发送对象数、实际送达数、重复发送数未知。 [Text Request 案例](https://www.textrequest.com/case-studies/joseph-giannone) |

## 回放口径

- `public_source` 测公开需求能否进入人工审核流程。原帖明确邀请、允许的渠道、服务匹配以及有效期全部符合时才通过入选条件。历史回放分别检查发帖当日和目前的过期状态。
- `existing_followup` 测已经有咨询关系时能否生成待审跟进。`elapsed_hours` 对已发报价表示发出后过去的小时数，对约定回访表示距约定时间过去的小时数，负数表示尚未到期。`previous_followup_sent` 模拟针对同一报价证据已完成过一次跟进。
- `basis` 写明历史回放、改条件模拟或已观察的结果。`outcome_only` 行不参与规则准确率，公开回复也不计入本项目的转化数字。
- 项目做经授权的试点时，按唯一需求分别记录经营者批准、实际发出、平台确认、客户回复、有效回复和预约。确认收到、继续讨论、明确拒绝都属于回复，再按原消息判断是否有效。公开资料和离线回放无法给出本项目的真实回复率。

## 工作台验收

从侧栏打开「公开需求」。上方统计按北京时间的首联登记日期筛选，点数字能打开构成该数字的需求列表。只确认收到、明确拒绝和有效回复都计入「有回复」。只有能继续处理的业务回复才建立咨询并计入「有效回复」。首次成功登记预约计入「曾确认预约」，改约和取消不会重复计数。演练与正式分开，原有回复没有可核实的时间时保留为空。

```sh
go test ./internal/office -run 'TestPublicOutreachEvidence|TestPostgresOutreachLifecycle|TestPostgresFollowupLifecycle' -count=1 -v
```

使用隔离的 `OFFICE_TEST_DATABASE_URL` 运行 PostgreSQL 测试。浏览器可以在「演练记录」中创建一条需求，分别登记确认收到、有效回复和预约，再从四个数字回查对应原帖与咨询。上线前仍需要经授权的账号、小规模真实触达和可核对的回复记录。
