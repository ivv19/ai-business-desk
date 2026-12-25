import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";

const runId = randomUUID();
const suffix = runId.slice(0, 12);
const timeline = [];
const funnel = { inquiries: 1, qualified: 1, booked: 1, completed: 1 };
const emptyFunnel = { inquiries: 0, qualified: 0, booked: 0, completed: 0 };

function isolatedOrigin(variable, port) {
  const address = new URL(process.env[variable] || `http://127.0.0.1:${port}`);
  assert(
    ["http:", "https:"].includes(address.protocol) &&
      ["127.0.0.1", "[::1]"].includes(address.hostname) &&
      address.pathname === "/" && !address.username && !address.password &&
      !address.search && !address.hash && Number(address.port) >= 1024,
    `Set ${variable} to a bare loopback origin on an explicit QA port.`,
  );
  assert.notEqual(address.port, "8080", "Use match-specific QA instances, not the preview listener.");
  return address;
}

function client(origin) {
  let cookie = "";
  async function request(path, { status = 200, method = "GET", body, signed = true, session } = {}) {
    assert(path.startsWith("/") && !path.startsWith("//"), "Expected a local request path.");
    const headers = new Headers();
    if (method !== "GET") headers.set("Origin", origin.origin);
    if (body !== undefined) headers.set("Content-Type", "application/json");
    if (session || signed && cookie) headers.set("Cookie", session || cookie);
    const response = await fetch(new URL(path, origin), {
      method, headers, body: body === undefined ? undefined : JSON.stringify(body),
      redirect: "error", signal: AbortSignal.timeout(12_000),
    });
    assert.equal(response.status, status, `${method} ${path}: unexpected status`);
    if (path === "/api/login" && response.ok) {
      const cookieHeader = response.headers.get("Set-Cookie");
      assert(cookieHeader && /;\s*HttpOnly\b/i.test(cookieHeader), "Login must issue an HttpOnly cookie.");
      cookie = cookieHeader.split(";", 1)[0];
    }
    return response.headers.get("Content-Type")?.includes("application/json") ? response.json() : response.text();
  }
  return { request, session: () => cookie };
}

function record(actor, event) {
  timeline.push({ actor, event });
}

async function authenticate(account, password) {
  await account.request("/healthz", { signed: false });
  await account.request("/readyz", { signed: false });
  await account.request("/api/session", { status: 401, signed: false });
  await account.request("/api/login", { method: "POST", body: { password } });
  await account.request("/api/session");
}

function leadPath(id) {
  return `/api/owner/leads/${encodeURIComponent(id)}`;
}

function leadAction(account, actor, id, actionName, fields = {}, status = 200) {
  return account.request(`${leadPath(id)}/actions`, {
    method: "POST", status,
    body: { request_key: `pilot:${runId}:${actor}:${actionName}`, action: actionName, ...fields },
  });
}

async function publishService(account, actor, title) {
  let state = await account.request("/api/owner/setup");
  if (!state.can_open_workbench) {
    if (state.stage === "identity") {
      state = await account.request("/api/owner/setup/identity", {
        method: "PUT", body: { identity_kind: "个人经营者", display_name: title, business: "合成业务演练" },
      });
    }
    assert.equal(state.stage, "setup");
    await account.request("/api/owner/setup/finish", { method: "POST", body: {} });
  }
  const previous = (await account.request("/api/owner/service")).published;
  const body = {
    title,
    summary: "隔离环境中的线上接待与交付验证。",
    audience: actor === "team" ? "希望试用的模拟经营者" : "模拟小商家的客户",
    deliverable: actor === "team" ? "一页合成开通建议" : "一份合成拍摄方案",
    price: "仅供演练，不收费",
    duration: 30,
  };
  await account.request("/api/owner/service", { method: "PUT", body });
  if (previous) {
    assert.equal((await account.request("/api/service")).title, previous.title, "Unpublished service leaked.");
  } else {
    await account.request("/api/service", { status: 404 });
  }
  await account.request("/api/owner/service/publish", { method: "POST" });
  assert.equal((await account.request("/api/service")).title, title);
  assert((await account.request("/", { signed: false })).includes(title), "Customer HTML lacks the published service.");
  record(actor, "服务草稿、审核后发布和访客页面验收");
}

async function recordContent(account, actor, channel) {
  const item = await account.request("/api/owner/content", {
    method: "POST",
    status: 201,
    body: {
      channel, title: `虚拟试点内容 ${actor} ${suffix}`, topic: "介绍接待流程",
      audience: "模拟经营者", customer_profile: "希望安排初次咨询的模拟客户",
      scene: "工作期间收到咨询", proof: "隔离测试合成数据；没有对外发布",
      cta: "通过模拟咨询表单预约",
    },
  });
  assert(item.id && item.status === "draft" && item.copy && item.shots?.length && item.image_brief,
    "Expected a draft with copy, shots and an image prompt.");
  const path = `/api/owner/content/${item.id}`;
  const link = `https://example.test/virtual-pilot/${runId}/${actor}`;
  const change = (action, body, status = 200) => account.request(`${path}/actions`, {
    method: "POST", body: { action, ...body }, status,
  });
  await change("publish", { link }, 409);
  assert.equal((await change("approve")).status, "approved");
  assert.equal((await change("publish", { link })).link, link);
  await change("measure", { views: 24, inquiries: 4, qualified: 2 });
  record(actor, `${channel} 合成内容已生成、审核并登记模拟发布链接`);
  return { id: item.id, channel, path };
}

async function submitAndDeliver(account, actor, content, appointmentHours) {
  const source = content.channel;
  const intake = {
    request_key: `pilot:${runId}:${actor}:intake`,
    contact: `pilot-${actor}-${suffix}@example.test`,
    scenario: "演练用：想核对最近一次咨询、预约与交付",
    goal: "完成一笔合成业务并保留回执",
    preferred_time: "演练日历时间",
    source,
    content_id: content.id,
  };
  const submit = (status, body = intake) => account.request("/api/leads", {
    method: "POST", status, body, signed: false,
  });
  const ticket = await submit(201);
  assert.equal(ticket.status, "new");
  assert(ticket.id && !Object.hasOwn(ticket, "contact") && !Object.hasOwn(ticket, "scenario"),
    "Public receipt exposed private form fields.");
  assert.equal((await submit(201)).id, ticket.id, "Intake replay duplicated a lead.");
  await submit(409, { ...intake, goal: "尝试复用同一个请求编号改写资料" });
  await account.request(leadPath(ticket.id), { signed: false, status: 401 });
  const received = await account.request(leadPath(ticket.id));
  assert.equal(received.lead.content_id, content.id);
  assert.equal(received.lead.source, source);
  assert.equal(received.lead.content_evidence, "visitor_provided");
  assert.equal(received.lead.intake_decision.route, "review");
  record(actor, "客户提交、回执隐私、重复请求和内容归因已验收");

  await leadAction(account, actor, ticket.id, "complete", { note: "未预约，不可提前标为交付" }, 409);
  await leadAction(account, actor, ticket.id, "qualify");
  const jitter = Number.parseInt(suffix.slice(0, 6), 16) % (180 * 24 * 60);
  const syntheticStart = new Date(Date.now() + (appointmentHours * 60 + jitter) * 60_000).toISOString();
  const booked = await leadAction(account, actor, ticket.id, "schedule", { scheduled_at: syntheticStart });
  assert.equal(booked.appointment_status, "scheduled");
  const delivered = await leadAction(account, actor, ticket.id, "complete", { note: "演练已交付一页结果。" });
  assert.equal(delivered.appointment_status, "completed");
  assert.equal(delivered.status, "completed");
  assert.equal(delivered.amount_minor, 0, "The drill must not record a payment.");
  const { events } = await account.request(leadPath(ticket.id));
  assert.deepEqual(events.map(({ action }) => action), ["created", "qualify", "schedule", "complete"]);
  const result = await account.request(`${content.path}/impact`);
  assert.deepEqual(result, {
    visitor_provided: funnel, operator_recorded: emptyFunnel, unknown: emptyFunnel,
  }, "Recorded platform counts must stay distinct from this business funnel.");
  record(actor, "有效咨询、预约、交付与一方漏斗一致");
  return { id: ticket.id, stage_events: events.map(({ action }) => action), measured_funnel: result };
}

async function run() {
  assert.equal(process.env.DESK_QA_ALLOW_WRITES, "1", "Set DESK_QA_ALLOW_WRITES=1 for isolated QA databases.");
  const team = isolatedOrigin("DESK_QA_TEAM_URL", 18087);
  const merchant = isolatedOrigin("DESK_QA_MERCHANT_URL", 18088);
  const teamPassword = process.env.DESK_QA_TEAM_PASSWORD;
  const merchantPassword = process.env.DESK_QA_MERCHANT_PASSWORD;
  assert(team.port !== merchant.port, "Provide two independent QA listeners.");
  assert(teamPassword && merchantPassword && teamPassword !== merchantPassword,
    "Provide distinct DESK_QA_TEAM_PASSWORD and DESK_QA_MERCHANT_PASSWORD values.");
  const office = client(team);
  const store = client(merchant);
  await authenticate(office, teamPassword);
  await store.request("/api/login", { method: "POST", body: { password: teamPassword }, status: 401 });
  await store.request("/api/session", { session: office.session(), status: 401 });
  await authenticate(store, merchantPassword);
  await office.request("/api/session", { session: store.session(), status: 401 });
  record("shared", "独立登录、拒绝对方的口令与会话");

  const teamTitle = `团队模拟接待服务 ${suffix}`;
  await publishService(office, "team", teamTitle);
  const teamContent = await recordContent(office, "team", "douyin");
  const prospect = await submitAndDeliver(office, "team", teamContent, 24);
  await store.request(leadPath(prospect.id), { status: 404 });
  const invitation = await leadAction(office, "team", prospect.id, "invite", { note: "隔离演练：已发出口头邀请。" });
  assert.equal(invitation.pilot_status, "invited");
  const accepted = await leadAction(office, "team", prospect.id, "accept", { note: "隔离演练：第二经营者接受试用。" });
  assert.equal(accepted.pilot_status, "accepted");
  record("team", "邀请并确认试用");

  await publishService(store, "merchant", `第二经营者独立配置 ${suffix}`);
  assert.equal((await office.request("/api/service")).title, teamTitle);
  const merchantContent = await recordContent(store, "merchant", "xiaohongshu");
  const customer = await submitAndDeliver(store, "merchant", merchantContent, 48);
  await office.request(leadPath(customer.id), { status: 404 });
  record("shared", "双方服务与线索各自隔离");

  const activation = await leadAction(office, "team", prospect.id, "activate", {
    note: `隔离演练：第二经营者在独立实例处理并交付了合成咨询；回执 ${customer.id}。`,
  });
  assert.equal(activation.pilot_status, "activated");
  const teamReport = await office.request(leadPath(prospect.id));
  assert.deepEqual(teamReport.events.map(({ action }) => action),
    ["created", "qualify", "schedule", "complete", "invite", "accept", "activate"]);
  assert(teamReport.events.at(-1).note.includes(customer.id), "Activation must cite synthetic work in the other instance.");
  record("team", "核对第二经营者第一条业务后登记模拟启用");

  console.log(JSON.stringify({
    passed: true, mode: "synthetic_two_instances", external_publications: false, payments_recorded: false,
    team: { content_id: teamContent.id, lead_id: prospect.id, events: teamReport.events.length, activation: activation.pilot_status },
    merchant: { content_id: merchantContent.id, lead_id: customer.id, events: customer.stage_events.length, completed: true },
    timeline,
  }, null, 2));
}

run().catch((error) => {
  console.error(`Virtual pilot failed: ${error.message}`);
  if (timeline.length) console.error(JSON.stringify({ verified_steps: timeline }));
  process.exitCode = 1;
});
