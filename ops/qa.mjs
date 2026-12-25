import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { performance } from "node:perf_hooks";
import { pathToFileURL } from "node:url";
import { parseArgs } from "node:util";

const runID = randomUUID();

function config(args) {
  const { positionals, values } = parseArgs({
    args, allowPositionals: true, options: {
      lead: { type: "string" },
      requests: { type: "string", default: "300" },
      concurrency: { type: "string", default: "24" },
      "p95-ms": { type: "string", default: "1000" },
    },
  });
  const [command] = positionals;
  assert(positionals.length === 1 && ["smoke", "pressure", "persisted"].includes(command),
    "Usage: node ops/qa.mjs smoke|pressure|persisted [--requests=300 --concurrency=24 --p95-ms=1000 --lead=<id>]");
  const base = new URL(process.env.DESK_QA_BASE_URL || "http://127.0.0.1:8080");
  assert(
    ["http:", "https:"].includes(base.protocol) &&
    ["localhost", "127.0.0.1", "[::1]"].includes(base.hostname) &&
    base.pathname === "/" && !base.search && !base.hash && !base.username && !base.password,
    "Use a plain loopback origin in DESK_QA_BASE_URL.",
  );
  if (command !== "persisted") {
    assert.equal(process.env.DESK_QA_ALLOW_WRITES, "1",
      "Smoke and pressure mutate an isolated synthetic database. Set DESK_QA_ALLOW_WRITES=1 to run.");
  }
  const password = process.env.DESK_QA_PASSWORD;
  assert(password, "Set DESK_QA_PASSWORD to the isolated instance's owner password.");
  if (command === "persisted") assert(values.lead, "Provide --lead=<id> from the smoke output.");
  const requests = Number(values.requests);
  const concurrency = Number(values.concurrency);
  const p95Limit = Number(values["p95-ms"]);
  assert(Number.isInteger(requests) && requests > 0 && requests <= 10_000, "requests must be 1–10000");
  assert(Number.isInteger(concurrency) && concurrency > 0 && concurrency <= 150, "concurrency must be 1–150");
  assert(Number.isFinite(p95Limit) && p95Limit > 0, "p95-ms must be positive");
  return {
    base, command, password, lead: values.lead, requests, concurrency, p95Limit,
    media: process.env.DESK_QA_MEDIA === "1",
  };
}

function client(base) {
  let cookie = "";
  return async (path, { method = "GET", body, owner = false, binary = false } = {}) => {
    const headers = new Headers();
    if (method !== "GET") headers.set("Origin", base.origin);
    if (body !== undefined) headers.set("Content-Type", "application/json");
    if (owner && cookie) headers.set("Cookie", cookie);
    const response = await fetch(new URL(path, base), {
      method, headers, body: body === undefined ? undefined : JSON.stringify(body),
      redirect: "error", signal: AbortSignal.timeout(binary ? 40_000 : 12_000),
    });
    const media = response.headers.get("Content-Type") || "";
    const raw = binary ? Buffer.from(await response.arrayBuffer()) : await response.text();
    const data = !binary && raw && media.includes("json") ? JSON.parse(raw) : raw;
    if (response.ok && path === "/api/login") {
      const session = response.headers.get("Set-Cookie");
      assert(session, "Login response must establish an owner session");
      assert(/;\s*HttpOnly\b/i.test(session), "Owner cookie must be HttpOnly");
      cookie = session.split(";", 1)[0];
    }
    return { status: response.status, data, media };
  };
}

function expect(result, allowed, label) {
  assert(allowed.includes(result.status),
    `${label}: expected HTTP ${allowed.join("/")}, got ${result.status}`);
  return result.data;
}

async function setup(call, password) {
  for (const path of ["/healthz", "/readyz"]) expect(await call(path), [200], path);
  expect(await call("/api/session"), [401], "Anonymous session");
  expect(await call("/api/owner/leads"), [401], "Anonymous lead access");
  expect(await call("/api/login", { method: "POST", body: { password } }), [200, 204], "Owner login");
  expect(await call("/api/session", { owner: true }), [200], "Owner session");
}

async function finishTestSetup(call) {
  const owner = { owner: true };
  let state = expect(await call("/api/owner/setup", owner), [200], "Read test onboarding");
  if (state.can_open_workbench) return;
  if (state.stage === "identity") {
    state = expect(await call("/api/owner/setup/identity", {
      ...owner, method: "PUT",
      body: { identity_kind: "个人经营者", display_name: "隔离验收工作台", business: "合成咨询复测" },
    }), [200], "Save test identity");
  }
  assert.equal(state.stage, "setup");
  expect(await call("/api/owner/setup/finish", { ...owner, method: "POST", body: {} }), [200], "Finish test onboarding");
}

function leadBody(label, source = "manual", extra = {}) {
  return {
    request_key: randomUUID(),
    contact: `qa-${label}-${runID.slice(0, 8)}@example.test`,
    scenario: "隔离测试场景：剪辑团队忙时遗漏项目咨询",
    goal: "验证提交、安排时间和接待交付",
    preferred_time: "工作日下午",
    source,
    ...extra,
  };
}

async function action(call, id, action, body = {}) {
  return call(`/api/owner/leads/${encodeURIComponent(id)}/actions`, {
    method: "POST", owner: true, body: { request_key: randomUUID(), action, ...body },
  });
}

async function manualLead(call, label, source) {
  const lead = expect(await call("/api/owner/leads", {
    method: "POST", owner: true, body: leadBody(label, source, { is_test: true }),
  }), [200, 201], `Create ${source} lead`);
  assert(lead.id, "Manual intake must provide a lead ID");
  assert.equal(lead.is_test, true, "Manual synthetic intake should be marked as test");
  assert.equal(lead.source, source, "Origin channel must survive intake");
  return lead;
}

async function testService(call) {
  const owner = { owner: true };
  let old = expect(await call("/api/owner/service", owner), [200], "Load service");
  if (!old.published) {
    expect(await call("/api/service"), [404], "Fresh workspace is not yet accepting inquiries");
    old = expect(await call("/api/owner/service/publish", { ...owner, method: "POST" }), [200], "Activate the synthetic starter service");
  }
  assert(old.draft && old.published, "Smoke expects the published starter service");
  const fields = ["title", "summary", "audience", "deliverable", "price", "duration"];
  const clean = (entry) => Object.fromEntries(fields.map((field) => [field, entry[field]]));
  const service = { ...clean(old.draft), title: `验收服务 ${runID.slice(0, 12)}` };
  const put = async (fields) => expect(await call("/api/owner/service", { ...owner, method: "PUT", body: fields }), [200, 204], "Save service draft");
  const post = async (action) => expect(await call(`/api/owner/service/${action}`, { ...owner, method: "POST" }), [200, 204], action);
  try {
    await put(service);
    const unchanged = expect(await call("/api/service"), [200], "Load existing public service");
    assert.equal(unchanged.title, old.published.title, "Unpublished draft leaked onto public page");
    await post("publish");
    const published = expect(await call("/api/service"), [200], "Load updated public service");
    assert.equal(published.title, service.title);
    const page = expect(await call("/"), [200], "Public SSR page");
    assert.match(page, new RegExp(service.title), "Published service should be rendered in initial HTML");
    await post("unpublish");
    expect(await call("/api/service"), [404], "Withdraw public service");
  } finally {
    await put(clean(old.published));
    await post("publish");
    await put(clean(old.draft));
  }
}

async function testContent(call, media, testLeadId) {
  const owner = { owner: true };
  const draft = expect(await call("/api/owner/content", {
    method: "POST", ...owner,
    body: {
      channel: "douyin", title: "剪片时怎样接询价", topic: "录一条接待示意",
      audience: "独立剪辑师", customer_profile: "需要公司宣传片的客户",
      scene: "交付集中时在微信收到询价", proof: "已确认可公开的模拟示例",
      cta: "通过站内咨询发一个脱敏场景",
    },
  }), [200, 201], "Create content draft");
  assert(draft.id, "Content draft must have an ID");
  for (const field of ["copy", "shots", "image_brief"]) {
    assert(draft[field]?.length > 0, `Draft must include ${field}`);
  }
  const update = (action, body) => call(`/api/owner/content/${draft.id}/actions`, {
    ...owner, method: "POST", body: { action, ...body },
  });
  const link = `https://example.test/${runID}`;
  expect(await update("publish", { link }), [400, 409, 422], "Prevent publication before review");
  expect(await update("approve"), [200, 204], "Approve content draft");
  expect(await update("publish", { link }), [200, 204], "Record manual publication");
  expect(await update("measure", { views: 100, inquiries: 8, qualified: 3 }), [200, 204], "Record observed metrics");
  const list = expect(await call("/api/owner/content", owner), [200], "List content");
  const saved = list.find((entry) => entry.id === draft.id);
  assert(saved, "Approved draft disappeared from list");
  assert.equal(saved.link, link);
  assert.equal(saved.views, 100);
  assert.equal(saved.inquiries, 8);
  assert.equal(saved.qualified, 3);
  const impactPath = `/api/owner/content/${draft.id}/impact`;
  const impact = async () => expect(await call(impactPath, owner), [200], "Read content impact");
  const emptyFunnel = { inquiries: 0, qualified: 0, booked: 0, completed: 0 };
  assert.deepEqual((await impact()).operator_recorded, emptyFunnel);
  expect(await action(call, testLeadId, "attribute_content", {
    content_id: draft.id, note: "隔离演练记录，不计到经营结果",
  }), [200, 204], "Associate content with a test lead");
  const intake = leadBody("content-visitor", "web");
  expect(await call("/api/leads", {
    method: "POST", body: { ...intake, content_id: draft.id },
  }), [200, 201], "Receive a visitor-provided content association");
  assert.deepEqual(await impact(), {
    operator_recorded: emptyFunnel,
    visitor_provided: { ...emptyFunnel, inquiries: 1 },
    unknown: emptyFunnel,
  }, "Business impact must exclude test leads and stay independent of platform counts");
  if (media) {
    const endpoint = `/api/owner/content/${draft.id}/media`;
    const cover = await call(`${endpoint}/cover`, { ...owner, binary: true });
    const png = expect(cover, [200], "Download PNG cover");
    assert.match(cover.media, /^image\/png\b/);
    assert.equal(png.subarray(0, 8).toString("hex"), "89504e470d0a1a0a", "Invalid PNG file signature");
    const video = await call(`${endpoint}/video`, { ...owner, binary: true });
    const mp4 = expect(video, [200], "Download MP4");
    assert.match(video.media, /^video\/mp4\b/);
    assert.equal(mp4.subarray(4, 8).toString("ascii"), "ftyp", "Invalid MP4 file signature");
  }
}

async function verifyCompleted(call, id) {
  const item = expect(await call(`/api/owner/leads/${encodeURIComponent(id)}`, { owner: true }), [200], "Load completed lead");
  assert.equal(item.lead.id, id);
  assert.equal(item.lead.status, "completed");
  assert.equal(item.lead.appointment_status, "completed");
  assert.equal(item.lead.pilot_status, "activated");
  assert.equal(item.lead.amount_minor, 100, "Payment must be recorded independently");
  for (const name of ["schedule", "complete", "invite", "accept", "activate", "payment"]) {
    assert.equal(item.events.filter((event) => event.action === name).length, 1, `Exactly one audit event for ${name}`);
  }
}

async function smoke(call, media) {
  await testService(call);
  const intake = leadBody("web", "web");
  const send = (body) => call("/api/leads", { method: "POST", body });
  const browser = expect(await send(intake), [200, 201], "Submit public inquiry");
  assert(browser.id, "Public form should return an inquiry receipt");
  const replay = expect(await send(intake), [200, 201], "Replay public inquiry");
  assert.equal(browser.id, replay.id, "Form replay created a duplicate");
  expect(await send({ ...intake, goal: "不同的请求内容" }), [409], "Prevent rewriting a previous submission key");
  assert(!Object.hasOwn(browser, "contact"), "Anonymous receipt must omit private details");
  const unknown = expect(await send(leadBody("unknown", "")), [200, 201], "Submit public inquiry without a source");
  const unknownDetail = expect(await call(`/api/owner/leads/${unknown.id}`, { owner: true }), [200], "Read unassigned source");
  assert.equal(unknownDetail.lead.source, "unknown");
  const leads = await Promise.all([manualLead(call, "public", "douyin"), manualLead(call, "private", "wechat")]);
  expect(await action(call, leads[0].id, "link_channel", {
    source: "wechat", note: "演练：客户主动选择切换沟通入口",
  }), [200, 204], "Record authorized channel continuation");
  const channel = expect(await call(`/api/owner/leads/${leads[0].id}`, { owner: true }), [200], "Read original source and new touchpoint");
  assert.equal(channel.lead.source, "douyin", "Continuation must preserve the first source");
  assert.equal(channel.events.find((event) => event.action === "link_channel")?.payload?.source, "wechat");
  for (const lead of leads) {
    expect(await action(call, lead.id, "complete", { note: "尚未预约" }), [409], "Reject invalid transition");
    expect(await action(call, lead.id, "qualify"), [200, 204], "Qualify lead");
  }
  // Random future minute keeps repeated smoke runs independent.
  const minute = Number.parseInt(runID.slice(0, 6), 16) % 400_000;
  const scheduled_at = new Date((Math.floor(Date.now() / 60_000) + 1440 + minute) * 60_000).toISOString();
  const results = await Promise.all(leads.map((lead) => action(call, lead.id, "schedule", { scheduled_at })));
  const winner = results.findIndex((result) => [200, 204].includes(result.status));
  assert(winner >= 0, "One requester must acquire the appointment");
  expect(results[1 - winner], [409], "Reject double booking of the same slot");
  const id = leads[winner].id;
  const outcome = { request_key: randomUUID(), note: "已交付一页接待改造建议" };
  expect(await action(call, id, "complete", outcome), [200, 204], "Record delivery");
  expect(await action(call, id, "complete", outcome), [200, 204], "Replay delivery");
  expect(await action(call, id, "invite", { note: "邀请试用" }), [200, 204], "Invite external pilot");
  expect(await action(call, id, "accept", { note: "商家确认试用" }), [200, 204], "Record pilot acceptance");
  expect(await action(call, id, "activate", { note: "商家用真实入口独立处理了首条咨询；隔离验收数据。" }), [200, 204], "Record activation evidence");
  expect(await action(call, id, "payment", { amount_minor: 100, note: "隔离验收，不涉及真实收款" }), [200, 204], "Record payment separately");
  await verifyCompleted(call, id);
  await testContent(call, media, id);
  return {
    checks: "service lifecycle, SSR, public intake, channel intake, action replay, concurrent booking, pilot, content workflow and impact",
    media_downloads_checked: media, persisted_lead_id: id,
  };
}

async function workerPool(count, concurrency, fn) {
  let index = 0;
  await Promise.all(Array.from({ length: Math.min(count, concurrency) }, async () => {
    while (index < count) {
      const next = index++;
      await fn(next);
    }
  }));
}

function percentile(sorted, share) {
  return Number(sorted[Math.ceil(sorted.length * share) - 1].toFixed(2));
}

async function pressure(call, settings) {
  const write = (body) => call("/api/owner/leads", { method: "POST", owner: true, body });
  const racing = leadBody("shared", "douyin", { is_test: true });
  const repeated = new Set();
  const raceCount = Math.max(2, Math.min(settings.concurrency, 24));
  await workerPool(raceCount, raceCount, async () => {
    const lead = expect(await write(racing), [200, 201], "Concurrent replay");
    assert(lead.id);
    repeated.add(lead.id);
  });
  assert.equal(repeated.size, 1, "Concurrent replay returned multiple lead IDs");
  const [existingID] = repeated;
  const detail = expect(await call(`/api/owner/leads/${encodeURIComponent(existingID)}`, { owner: true }), [200], "Check race audit trail");
  assert.equal(detail.events.length, 1, "Concurrent replay inserted more than one intake event");
  const elapsed = [];
  const errors = [];
  const ids = new Set();
  const start = performance.now();
  await workerPool(settings.requests, settings.concurrency, async (index) => {
    const before = performance.now();
    try {
      const lead = expect(await write(leadBody(index, index % 2 ? "wechat" : "douyin", { is_test: true })), [200, 201], "Synthetic write");
      assert(lead.id && lead.is_test && lead.id !== existingID, "Invalid or reused synthetic lead ID");
      ids.add(lead.id);
    } catch (error) {
      errors.push(error.message);
    } finally {
      elapsed.push(performance.now() - before);
    }
  });
  const duration = performance.now() - start;
  elapsed.sort((first, second) => first - second);
  return {
    requests: settings.requests, concurrency: settings.concurrency, retries_same_key: raceCount,
    unique_leads: ids.size, failures: errors.length, first_errors: [...new Set(errors)].slice(0, 3),
    duration_seconds: Number((duration / 1000).toFixed(3)),
    requests_per_second: Number((settings.requests * 1000 / duration).toFixed(2)),
    p50_ms: percentile(elapsed, .5), p95_ms: percentile(elapsed, .95),
    p99_ms: percentile(elapsed, .99), p95_limit_ms: settings.p95Limit,
  };
}

export async function main(args) {
  const settings = config(args);
  const call = client(settings.base);
  await setup(call, settings.password);
  if (settings.command !== "persisted") await finishTestSetup(call);
  if (settings.command === "smoke") {
    console.log(JSON.stringify({ passed: true, ...(await smoke(call, settings.media)) }, null, 2));
  } else if (settings.command === "pressure") {
    const report = await pressure(call, settings);
    const passed = report.failures === 0 && report.unique_leads === settings.requests && report.p95_ms <= settings.p95Limit;
    console.log(JSON.stringify({ passed, ...report }, null, 2));
    if (!passed) process.exitCode = 1;
  } else {
    await verifyCompleted(call, settings.lead);
    console.log(JSON.stringify({ passed: true, persisted_lead_id: settings.lead }));
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main(process.argv.slice(2)).catch((error) => {
    console.error(`Desk QA failed. ${error.message}`);
    process.exitCode = 1;
  });
}
