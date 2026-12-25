import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { readFile } from "node:fs/promises";
import { join } from "node:path";

const base = new URL(process.env.DESK_QA_BASE_URL || "http://127.0.0.1:18089");
assert(["127.0.0.1", "[::1]"].includes(base.hostname) && base.port && base.port !== "8080",
  "Run only against a dedicated loopback QA listener, away from the preview database");
assert(process.env.DESK_QA_ALLOW_WRITES === "1" && process.env.DESK_QA_PASSWORD,
  "Set DESK_QA_ALLOW_WRITES=1 and an isolated instance's DESK_QA_PASSWORD");

let cookie = "";
async function call(path, { body, method = body === undefined ? "GET" : "POST", status = 200, owner = true } = {}) {
  const headers = new Headers();
  if (owner && cookie) headers.set("Cookie", cookie);
  const form = body instanceof FormData;
  if (body !== undefined && !form) headers.set("Content-Type", "application/json");
  const response = await fetch(new URL(path, base), {
    method, headers, body: body === undefined || form ? body : JSON.stringify(body),
    redirect: "error", signal: AbortSignal.timeout(12_000),
  });
  if (path === "/api/login" && response.ok) cookie = response.headers.get("set-cookie").split(";", 1)[0];
  const result = await response.json();
  assert.equal(response.status, status, method + " " + path + " " + (result.code || result.error || ""));
  return result;
}

async function upload(filename, data, visibility = "public", status = 201) {
  const form = new FormData();
  const type = filename.endsWith(".xlsx") ?
    "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" : "text/plain";
  form.set("file", new Blob([data], { type }), filename);
  form.set("visibility", visibility);
  const result = await call("/api/owner/knowledge/upload", { body: form, status });
  if (status === 201) assert.equal(result.status, "draft");
  return result;
}

const publish = (item, status = 200) =>
  call("/api/owner/knowledge/" + item.id + "/publish", { body: {}, status });
const setupAPI = (action = "") => "/api/owner/setup" + (action ? "/" + action : "");
const debug = [];
const priceData = await readFile(new URL("../examples/photographer/price-list.md", import.meta.url), "utf8");
const xlsxFixtures = process.env.DESK_QA_XLSX_FIXTURES;
const priceFilename = xlsxFixtures ? "price-list.xlsx" : "price-list.md";
const initialPrice = xlsxFixtures ? await readFile(new URL("../examples/photographer/price-list.xlsx", import.meta.url)) : priceData;
const fixture = (name) => readFile(join(xlsxFixtures, name));
const notesData = await readFile(new URL("../examples/photographer/booking-notes.txt", import.meta.url), "utf8");
const material = {
  task: "客户问多少钱、周六有空吗？",
  business_notes: "服务名称：个人外景摄影\n报价方式：以已发布价目为准\n服务时长：60 分钟\n交付内容：拍摄和精修",
};
const question = "想问单人外景写真多少钱、原片怎么给、临时改期怎么处理，周六下午有空吗？";
const publicInput = { request_key: randomUUID(), contact: "photo-qa@example.test", scenario: question, preferred_time: "周六下午" };

await call("/api/login", { body: { password: process.env.DESK_QA_PASSWORD } });
const setup = await call(setupAPI());
assert.equal(setup.stage, "identity", "Use a fresh isolated database");
assert.equal(setup.can_open_workbench, false, "Fresh operators cannot enter the workbench");
assert.deepEqual(setup.config_draft, {});
await call(setupAPI("trial"), { body: material, status: 409 });
await upload(priceFilename, initialPrice, "public", 409);
await publish({ id: "0".repeat(32) }, 409);
await call(setupAPI("finish"), { body: {}, status: 409 });
await call("/api/service", { owner: false, status: 404 });
await call("/api/leads", {
  owner: false, status: 404, body: { ...publicInput, request_key: randomUUID() },
});
assert.equal((await call(setupAPI())).can_open_workbench, false, "Rejected public traffic cannot open the workbench");
const identity = await call(setupAPI("identity"), {
  method: "PUT", body: { identity_kind: "个人经营者", display_name: "小林外景摄影", business: "以预约制拍摄外景写真" },
});
assert.equal(identity.stage, "setup");
assert.equal(identity.can_open_workbench, false);
const prices = await upload(priceFilename, initialPrice);
const notes = await upload("booking-notes.txt", notesData);
assert.ok(prices.facts.some((fact) => fact.key === "solo-outdoor" && fact.price_minor === 59900));
if (xlsxFixtures) {
  assert.equal((await upload(priceFilename, initialPrice)).id, prices.id, "identical workbook must not create another version");
  const solo = prices.facts.find((fact) => fact.key === "solo-outdoor");
  assert.equal(solo.sheet, "外景价目");
  assert.equal(solo.line, 2);
}
assert.ok(notes.facts.some((fact) => fact.key === "raw-photos" && fact.line > 0));
await publish(prices, 409);
const earlyDrafts = await call("/api/owner/knowledge");
assert.equal(earlyDrafts.find((item) => item.id === prices.id)?.status, "draft");
const trial = await call(setupAPI("trial"), { body: material });
assert.equal(trial.status, "simulated");
assert.ok(trial.fields.some((field) => field.key === "duration" && field.value === "60"));
assert.deepEqual((await call(setupAPI())).config_draft, {});
await call(setupAPI("apply"), {
  status: 409, body: { ...material, task: "另一个任务", selected: ["title"], trial_token: trial.trial_token },
});
await call(setupAPI("apply"), {
  status: 400, body: { ...material, selected: ["unknown"], trial_token: trial.trial_token },
});
const draftSetup = await call(setupAPI("apply"), {
  body: { ...material, selected: ["title", "duration"], trial_token: trial.trial_token },
});
assert.deepEqual(draftSetup.config_draft, { title: "个人外景摄影", duration: "60" });
await call("/api/service", { owner: false, status: 404 });
const enabled = await call(setupAPI("finish"), { body: {} });
assert.equal(enabled.stage, "ready");
assert.equal(enabled.can_open_workbench, true);
await call("/api/service", { owner: false, status: 404 });
await call("/api/leads", {
  owner: false, status: 404, body: { ...publicInput, request_key: randomUUID() },
});
debug.push("身份前禁止试跑和上传，启用前知识只可存草稿，逐项确认，启用不等于发布服务");
await call("/api/owner/service", {
  method: "PUT",
  body: { title: "个人外景摄影", summary: "预先沟通拍摄需求，确认档期后拍摄", audience: "需要单人或双人外景拍摄的客户",
    deliverable: "拍摄和精修", price: "按确认后的价目", duration: 60 },
});
await call("/api/service", { owner: false, status: 404 });
await call("/api/owner/service/publish", { body: {} });
assert.equal((await call("/api/service", { owner: false })).title, "个人外景摄影");
const submit = (body = publicInput) => call("/api/leads", { body, status: 201, owner: false });
const lead = await submit();
assert.equal((await submit()).id, lead.id);
const url = "/api/owner/leads/" + lead.id;
const generate = async (path = url, key = randomUUID()) =>
  (await call(path + "/reply", { body: { request_key: key } })).draft;
const action = (kind, body = {}, path = url) => call(path + "/actions", {
  body: { request_key: randomUUID(), action: kind, ...body },
});
const moderate = (kind, id, status = 200, path = url) => call(path + "/reply/" + kind, {
  status, body: { request_key: randomUUID(), draft_id: id, note: "隔离验收确认" },
});

const unpublished = await generate();
assert.doesNotMatch(unpublished.reply, /599|999|JPEG/);
assert.ok(unpublished.missing_fields.length > 0);
await publish(prices);
await publish(notes);
if (xlsxFixtures) {
  const uncertain = await upload("formula-price.xlsx", await fixture("price-formula.xlsx"));
  assert.ok(uncertain.issues.some((issue) => issue.sheet === "外景价目" && issue.line === 2 && /公式/.test(issue.message)));
  assert.equal((await publish(uncertain, 409)).code, "review_required");
  debug.push("Excel公式金额不能发布，待核对项保留表名和行号");
}
const internalPrices = await upload("private-prices.md", priceData.replace(" | 599 |", " | 399 |"), "internal");
await publish(internalPrices);
const key = randomUUID();
const grounded = await generate(url, key);
assert.equal((await generate(url, key)).id, grounded.id);
assert.equal(grounded.status, "pending_review");
assert.match(grounded.reply, /工作日参考价是\s*599\s*元/);
assert.match(grounded.reply, /周末能不能用这个套餐、具体多少钱，我再帮您确认/);
assert.ok(grounded.missing_fields.includes("package_applicability"));
assert.doesNotMatch(grounded.reply, /399/);
assert.match(grounded.reply, /JPEG|原片/);
assert.match(grounded.reply, /24/);
assert.match(grounded.reply, /还没有确认|尚未确认|待确认/);
assert.ok(grounded.references.some((fact) => fact.filename === priceFilename && fact.version === 1 &&
  (xlsxFixtures ? fact.sheet === "外景价目" && fact.line === 2 : fact.line > 0)));
assert.ok(grounded.references.some((fact) => fact.filename === "booking-notes.txt" && fact.line > 0));
debug.push("公开与人工线索，待审回复依据，排除草稿和内部资料，重复执行去重");

const revised = xlsxFixtures ? await fixture("price-revised.xlsx") : priceData.replace(" | 599 |", " | 699 |");
const v2 = await upload(priceFilename, revised);
assert.equal(v2.version, 2);
assert.match((await generate()).reply, /599/);
await publish(v2);
assert.equal((await moderate("approve", grounded.id, 409)).code, "reply_stale");
assert.equal((await moderate("handoff", grounded.id, 409)).code, "reply_stale");
assert.equal((await call(url)).lead.status, "new");
assert.ok(!(await call(url)).events.some((event) => event.action === "reply_handoff"));
const updated = await generate();
assert.match(updated.reply, /699/);
assert.doesNotMatch(updated.reply, /599|399/);
assert.ok(updated.references.some((fact) => fact.filename === priceFilename && fact.version === 2));
const reviewed = await moderate("approve", updated.id);
assert.equal(reviewed.draft.status, "approved");
assert.equal((await call(url)).lead.appointment_status, "none");

await action("qualify");
const booked = await action("schedule", {
  scheduled_at: new Date(Date.now() + 14 * 24 * 3600 * 1000).toISOString(),
  note: "合成验收，已由经营者确认时间",
});
assert.equal(booked.appointment_status, "scheduled");
const scheduledDraft = await generate();
assert.equal(scheduledDraft.appointment_status, "scheduled");
assert.ok(scheduledDraft.references.some((reference) => reference.kind === "appointment" && reference.record_id === lead.id));
assert.ok(!scheduledDraft.actions.includes("handoff"));
assert.equal((await moderate("handoff", scheduledDraft.id, 409)).code, "reply_handoff_unavailable");
const stillScheduled = await call(url);
assert.equal(stillScheduled.lead.status, "scheduled");
assert.ok(!stillScheduled.events.some((event) => event.action === "reply_handoff"));
await action("complete", { note: "已完成摄影验收" });
const completedDraft = await generate();
assert.equal((await moderate("handoff", completedDraft.id, 409)).code, "reply_handoff_unavailable");
assert.equal((await call(url)).lead.status, "completed");
assert.ok(!(await call(url)).events.some((event) => event.action === "reply_handoff"));
debug.push("周末条件价只作参考，价格改版阻止审批及转交，实际预约入账才可确认，已预约和已完成不可误转交");

const changing = await call("/api/owner/leads", {
  body: { ...publicInput, request_key: randomUUID(), contact: "changed-photo-qa@example.test", source: "manual", is_test: true },
  status: 201,
});
const changingURL = "/api/owner/leads/" + changing.id;
const oldRequest = await generate(changingURL);
assert.match(oldRequest.reply, /699/);
const newMessage = await call(changingURL + "/followup-events", {
  status: 201, body: { request_key: randomUUID(), kind: "customer_reply", note: "请问原片的文件格式是什么？" },
});
assert.equal(newMessage.lead_status, "needs_info");
await moderate("approve", oldRequest.id, 409, changingURL);
const changed = await generate(changingURL);
assert.match(changed.reply, /JPEG/);
assert.doesNotMatch(changed.reply, /699|周六|档期|套餐/, "Old pricing and appointment questions must not leak into the new answer");
debug.push("人工录入最新客户消息后旧待审回复失效，新草稿只处理原片问题");

const conflict = xlsxFixtures ?
  await upload("conflict-price.xlsx", await fixture("price-conflict.xlsx")) :
  await upload("conflict-price.md", priceData.replace(" | 599 |", " | 799 |"));
await publish(conflict);
const manual = await call("/api/owner/leads", {
  body: { ...publicInput, request_key: randomUUID(), contact: "manual-photo-qa@example.test", source: "manual", is_test: true },
  status: 201,
});
const manualURL = "/api/owner/leads/" + manual.id;
const partial = await generate(manualURL);
assert.doesNotMatch(partial.reply, /599|699|799/);
assert.ok(partial.missing_fields.length > 0);
assert.ok(partial.references.some((fact) => fact.filename === "booking-notes.txt"));
assert.equal((await moderate("approve", partial.id, 409, manualURL)).code, "reply_needs_handoff");
const handoffInput = { request_key: randomUUID(), draft_id: partial.id, note: "隔离验收确认" };
const handed = await call(manualURL + "/reply/handoff", { body: handoffInput });
assert.equal(handed.draft.status, "handoff");
assert.equal((await call(manualURL + "/reply/handoff", { body: handoffInput })).draft.id, partial.id);
const task = await call(manualURL);
assert.equal(task.lead.status, "handoff");
assert.equal(task.events.filter((event) => event.action === "handoff").length, 1);
assert.equal(task.events.filter((event) => event.action === "reply_handoff").length, 1);

const toClose = await call("/api/owner/leads", {
  body: { ...publicInput, request_key: randomUUID(), contact: "closed-photo-qa@example.test", source: "manual", is_test: true },
  status: 201,
});
const closedURL = "/api/owner/leads/" + toClose.id;
const beforeClose = await generate(closedURL);
await action("close", { note: "客户暂时结束咨询" }, closedURL);
assert.equal((await moderate("handoff", beforeClose.id, 409, closedURL)).code, "reply_already_reviewed");
const stillClosed = await call(closedURL);
assert.equal(stillClosed.lead.status, "closed");
assert.ok(!stillClosed.events.some((event) => event.action === "reply_handoff"));
debug.push("冲突价格屏蔽并保留政策出处，转交落实际待办且重复执行仅记一次，关闭咨询不可误转交");

console.log(JSON.stringify({ passed: true, checks: debug, lead_id: lead.id, handoff_lead_id: manual.id }, null, 2));
