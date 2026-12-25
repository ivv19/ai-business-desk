import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";

const base = new URL(process.env.DESK_QA_BASE_URL || "http://127.0.0.1:18091");
assert(["127.0.0.1", "[::1]"].includes(base.hostname) && base.port && base.port !== "8080",
  "Use an isolated loopback QA service");
assert(process.env.DESK_QA_ALLOW_WRITES === "1" && process.env.DESK_QA_PASSWORD,
  "Set DESK_QA_ALLOW_WRITES=1 and the isolated service's DESK_QA_PASSWORD");

let cookie;
async function call(path, body, status = 200) {
  const headers = new Headers();
  if (cookie) headers.set("Cookie", cookie);
  if (body !== undefined) headers.set("Content-Type", "application/json");
  const response = await fetch(new URL(path, base), {
    method: body === undefined ? "GET" : "POST", headers,
    body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(12000),
  });
  const result = await response.json();
  assert.equal(response.status, status, `${path}: ${result.code || result.error || ""}`);
  if (path === "/api/login") cookie = response.headers.get("set-cookie").split(";", 1)[0];
  return result;
}

const keyed = (data = {}) => ({ request_key: randomUUID(), ...data });
const root = "/api/owner/followups";
const leadPath = (lead) => `/api/owner/leads/${lead.id}`;
const timeAgo = (hours) => new Date(Date.now() - hours * 3600 * 1000).toISOString();
const scan = (request = keyed()) => call(`${root}/scan`, request);
const activity = (lead, kind, note, data = {}) =>
  call(`${leadPath(lead)}/followup-events`, keyed({ kind, note, ...data }), 201);
const add = (scenario, isTest = false) => call("/api/owner/leads", keyed({
  contact: `${randomUUID()}@example.test`, scenario, is_test: isTest, source: "manual",
}), 201);

await call(root, undefined, 401);
await call("/api/login", { password: process.env.DESK_QA_PASSWORD });
assert.deepEqual((await call(root)).items, [], "Use an isolated database with an empty follow-up queue");

const callback = await add("想约外景写真，下次再确认日期");
const quoted = await add("单人外景写真多少钱？");
const approvedOnly = await add("想了解原片交付");
const stopped = await add("约过回访，后来明确谢绝");
const tooSoon = await add("刚收到了报价");
const tooOld = await add("很久以前问了多少钱");
const testLead = await add("合成试跑线索", true);

for (const lead of [callback, stopped, testLead]) {
  await activity(lead, "callback_requested", "客户说「约定时间到了再联系我」",
    { occurred_at: timeAgo(48), due_at: timeAgo(24) });
}
await activity(stopped, "do_not_contact", "客户说不想再收到跟进消息");
await activity(quoted, "quote_sent", "原渠道实发报价 699 元", { occurred_at: timeAgo(49) });
await activity(tooSoon, "quote_sent", "原渠道实发报价 699 元", { occurred_at: timeAgo(47) });
await activity(tooOld, "quote_sent", "原渠道实发报价 699 元", { occurred_at: timeAgo(15 * 24) });
const reply = (await call(`${leadPath(approvedOnly)}/reply`, keyed())).draft;
await call(`${leadPath(approvedOnly)}/reply/approve`, keyed({ draft_id: reply.id }));

const scanRequest = keyed();
const first = await scan(scanRequest);
assert.deepEqual(first.items.map(({ lead_id, reason }) => [lead_id, reason]), [
  [callback.id, "callback_due"], [quoted.id, "quote_unanswered"],
]);
assert.ok(first.items.every((item) => item.evidence_event_id && item.evidence && item.draft));
assert.deepEqual((await scan(scanRequest)).items.map(({ id }) => id), first.items.map(({ id }) => id));
assert.deepEqual((await scan()).items.map(({ id }) => id), first.items.map(({ id }) => id));

const cancellation = await activity(callback, "customer_reply", "我先确认一下，外景写真会交原片吗？");
assert.equal(cancellation.cancelled_count, 1);
const rehearsal = await activity(testLead, "customer_reply", "演练一条新消息");
assert.equal(rehearsal.lead_status, "needs_info");
assert.equal(rehearsal.cancelled_count, 0);
assert.deepEqual((await call(root)).items.map(({ id }) => id), [first.items[1].id]);
const events = (await call(leadPath(callback))).events;
assert.ok(events.some(({ action }) => action === "followup_customer_reply"));
assert.ok(events.some(({ action }) => action === "followup_cancelled"));
const latest = (await call(`${leadPath(callback)}/reply`, keyed())).draft;
assert.match(latest.reply, /原片/);
assert.ok(latest.references.some(({ title }) => title.includes("原片")) || latest.missing_fields.includes("raw-photos"));

const disposition = await call(`${root}/${first.items[1].id}/mark-sent`, keyed({ note: "已在原渠道问客户是否需要约时间" }));
assert.equal(disposition.status, "sent_manually");
assert.deepEqual((await scan()).items, []);
assert.ok((await call(leadPath(quoted))).events.some(({ action }) => action === "followup_sent_manually"));
console.log("主动跟进验收通过：授权、优先级、报价窗口、退订排除、试跑隔离、重复扫描、客户回复撤销、人工发送回执。");
