import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { readFile, writeFile } from "node:fs/promises";
import { createServer } from "node:http";

const base = new URL(process.env.DESK_QA_BASE_URL || "http://127.0.0.1:18135");
const modelPort = Number(process.env.DESK_QA_MODEL_PORT || 18136);
const password = process.env.DESK_QA_PASSWORD;
const statePath = process.env.DESK_QA_DIGITAL_STATE;
const verify = process.argv.includes("--verify-after-restart");
assert(["127.0.0.1", "[::1]"].includes(base.hostname) && base.port && base.port !== "8080");
assert(password && statePath, "Use an isolated workbench password and state path");
assert(verify || process.env.DESK_QA_ALLOW_WRITES === "1", "Tests write synthetic data");

let cookie = "";
const key = () => ({ request_key: randomUUID() });
const paths = {
  setup: "/api/owner/setup",
  progress: "/api/owner/progress",
  schedule: "/api/owner/followups/schedule",
  content: "/api/owner/content",
};

async function call(path, { body, method = body === undefined ? "GET" : "POST", status = 200 } = {}) {
  const headers = new Headers();
  if (cookie) headers.set("Cookie", cookie);
  const form = body instanceof FormData;
  if (body !== undefined && !form) headers.set("Content-Type", "application/json");
  const response = await fetch(new URL(path, base), {
    method, headers, body: body === undefined || form ? body : JSON.stringify(body), signal: AbortSignal.timeout(12000)
  });
  const data = await response.json();
  assert.equal(response.status, status, `${path}: ${data.error || ""}`);
  if (path === "/api/login") cookie = response.headers.get("set-cookie").split(";", 1)[0];
  return data;
}

const post = (path, body, status = 200) => call(path, { body, status });
const put = (path, body) => call(path, { body, method: "PUT" });
const ask = (question, lead_id) => post(paths.progress, { question, ...(lead_id && { lead_id }) });
const contentAction = (id, action, fields = {}, status = 200) =>
  post(`${paths.content}/${id}/actions`, { action, ...fields }, status);
const makeup = (title) => ({
  channel: "xiaohongshu", title, topic: "外景写真准备", audience: "独立摄影师",
  customer_profile: "第一次约拍的客人", scene: "担心拍摄当天准备不全", proof: "本店公开的拍摄准备说明",
  cta: "向摄影师索取拍摄清单",
});

async function verifyPersisted() {
  const saved = JSON.parse(await readFile(statePath, "utf8"));
  await post("/api/login", { password });
  assert.equal((await call(paths.setup)).stage, "ready");
  assert.equal((await call(paths.schedule)).local_time, "10:15");
  assert.equal((await ask("这条咨询做到哪一步了", saved.lead)).items[0].lead_id, saved.lead);
  assert.equal((await call(paths.content + "/" + saved.draft)).status, "published");
  assert.ok((await call(paths.content + "/plans")).some((p) => p.last_draft_id === saved.draft));
  const analyses = await call(paths.content + "/analyses");
  assert.ok(analyses.some((item) => item.id === saved.analysis));
  console.log("重启后复查通过，配置、咨询进度、排期和内容分析均保留。");
}

async function verifyFeatures() {
  const received = [];
  const provider = createServer(async (req, res) => {
    try {
      assert.equal(req.method, "POST");
      const chunks = [];
      for await (const part of req) chunks.push(part);
      const body = JSON.parse(Buffer.concat(chunks).toString("utf8"));
      if (req.url === "/api/embed") {
        assert.equal(body.model, "bge-m3");
        assert.equal(body.truncate, false);
        assert.ok(body.input.every((entry) => !entry.includes("内部特殊口径")));
        res.setHeader("Content-Type", "application/json");
        res.end(JSON.stringify({ model: "bge-m3", embeddings: body.input.map((text, index) =>
          index === 0 || text.includes("原片交付") ? [1, 0] : [0, 1]) }));
        return;
      }
      assert.equal(req.url, "/v1/chat/completions");
      assert.equal(body.response_format.type, "json_schema");
      assert.equal(body.response_format.json_schema.strict, true);
      const original = body.messages.find((value) => value.role === "user").content;
      received.push(original);
      const evidence = original.includes("全部照片") ? "全部照片" : "几张精修";
      const output = {
        topics: [{ intent: "raw_files", evidence }],
        service: null, requested_date: null, requested_time: null,
      };
      res.setHeader("Content-Type", "application/json");
      if (original.includes("模拟故障")) {
        res.statusCode = 503;
        res.end("{}");
      } else {
        res.end(JSON.stringify({ choices: [{ finish_reason: "stop",
          message: { role: "assistant", content: JSON.stringify(output) } }] }));
      }
    } catch {
      res.statusCode = 400;
      res.end("{}");
    }
  });
  await new Promise((resolve, reject) => provider.listen(modelPort, "127.0.0.1", resolve).once("error", reject));
  try {
    await call(paths.progress, { body: { question: "今天有哪些预约" }, status: 401 });
    await post("/api/login", { password });
    assert.equal((await call(paths.setup)).stage, "identity", "Use a fresh, isolated database");
    await put(paths.setup + "/identity", { identity_kind: "个人经营者", display_name: "数字员工单机验收", business: "外景摄影" });
    const trial = await post(paths.setup + "/trial", {
      task: "想知道给几张精修", business_notes: "交付内容：六张精修", use_model: true,
    });
    assert.equal(trial.model_status, "succeeded");
    assert.deepEqual(trial.model_analysis.topics.map(({ intent }) => intent), ["raw_files"]);
    assert.match(trial.message, /六张精修/);
    assert.ok(received.every((query) => !query.includes("六张精修")), "Provider receives only the chosen inquiry");
    const fallback = await post(paths.setup + "/trial", {
      task: "模拟故障，问个报价", business_notes: "报价方式：核对后答复", use_model: true,
    });
    assert.equal(fallback.model_status, "unavailable");
    assert.match(fallback.message, /报价/);
    await post(paths.setup + "/finish", {});

    const lead = await post("/api/owner/leads", {
      ...key(), contact: "whole-qa@example.test", scenario: "结束后会把全部照片给我吗？", source: "manual",
    }, 201);
    const policyBlob = await readFile(new URL("../examples/photographer/booking-notes.txt", import.meta.url));
    const form = new FormData();
    form.set("file", new Blob([policyBlob], { type: "text/plain" }), "booking-notes.txt");
    form.set("visibility", "public");
    const policy = await post("/api/owner/knowledge/upload", form, 201);
    await post("/api/owner/knowledge/" + policy.id + "/publish", {});
    const internalForm = new FormData();
    internalForm.set("file", new Blob(["须知 | private | 内部特殊口径 | 仅内部核对"], { type: "text/plain" }), "internal-policy.txt");
    internalForm.set("visibility", "internal");
    const internal = await post("/api/owner/knowledge/upload", internalForm, 201);
    await post("/api/owner/knowledge/" + internal.id + "/publish", {});
    const search = "/api/owner/knowledge/search";
    assert.equal((await post(search, { question: "请问原片交付的格式" })).fact.key, "raw-photos");
    assert.equal((await post(search, { question: "内部特殊口径" })).status, "missing");
    const semantic = await post(search, { question: "成片以外还有什么会发给我", semantic: true });
    assert.equal(semantic.method, "semantic");
    assert.equal(semantic.fact?.key, "raw-photos");
    const reply = `/api/owner/leads/${lead.id}/reply`;
    const ordinary = await post(reply, key());
    assert.equal(ordinary.draft.model_intent, undefined);
    const modelRequest = { ...key(), use_model: true };
    const sentBefore = received.length;
    const assisted = await post(reply, modelRequest);
    assert.equal(assisted.draft.model_intent.status, "used");
    assert.ok(assisted.draft.references.some((item) => item.filename === "booking-notes.txt"));
    assert.equal((await post(reply, modelRequest)).draft.id, assisted.draft.id);
    await call(reply);
    assert.equal(received.length, sentBefore + 1);
    await post(`/api/owner/leads/${lead.id}/actions`, { ...key(), action: "handoff", note: "模拟明确转人工" });
    const handoff = await ask("哪些线索在等人工");
    assert.equal(handoff.status, "known");
    assert.ok(handoff.items.some(({ lead_id, events }) => lead_id === lead.id &&
      events.some(({ action, event_id }) => action === "handoff" && event_id)));
    assert.deepEqual((await ask("这个月成交总额会有多少")).items, []);
    assert.equal((await ask("这个月成交总额会有多少")).status, "insufficient_evidence");
    await put(paths.schedule, { enabled: true, local_time: "10:15" });
    const schedule = await call(paths.schedule);
    assert.equal(schedule.enabled, true);
    assert.match(new Date(schedule.next_run_at).toISOString(), /T02:15:00/);

    const seed = await post(paths.content, makeup("摄影准备范例"), 201);
    await put(paths.content + "/plans/xiaohongshu", {
      enabled: true, interval_days: 7, template_id: seed.id,
      next_run_at: new Date(Date.now() - 60_000).toISOString(),
    });
    await post(paths.content + "/plans/run", {});
    const plan = (await call(paths.content + "/plans")).find(({ channel }) => channel === "xiaohongshu");
    assert.ok(plan.last_draft_id);
    const draft = await call(paths.content + "/" + plan.last_draft_id);
    assert.equal(draft.status, "draft");
    const when = new Date(Date.now() + 3600_000).toISOString();
    await contentAction(draft.id, "schedule", { scheduled_at: when }, 409);
    await contentAction(draft.id, "approve", { copy: draft.copy });
    await contentAction(draft.id, "schedule", { scheduled_at: when });
    assert.ok((await call(paths.content + "/queue")).some((entry) => entry.id === draft.id && entry.state === "scheduled"));
    await contentAction(draft.id, "publication_failed", { failure: "合成验收，平台排期窗口失效" });
    assert.ok((await call(paths.content + "/queue")).some((entry) => entry.id === draft.id && entry.state === "failed"));
    await contentAction(draft.id, "schedule", { scheduled_at: when });
    await contentAction(draft.id, "publish", { link: "https://example.test/post" });
    assert.ok(!(await call(paths.content + "/queue")).some((entry) => entry.id === draft.id));

    const analysis = await post(paths.content + "/analyses", {
      title: "本店摄影短片", evidence: "开头提问，展示同光源效果，评论追问准备清单",
      hook: "不会摆姿势怎么办", structure: "提问、拍摄过程、效果对照", cta: "索取清单",
      views: 600, likes: 35, comments: 5, authorized: true,
    }, 201);
    assert.ok(analysis.observations.length && analysis.hypotheses.length);
    const generated = await post(paths.content + "/analyses/" + analysis.id + "/draft", makeup("从分析生成的草稿"), 201);
    assert.equal(generated.status, "draft");
    assert.equal(generated.analysis_id, analysis.id);
    await writeFile(statePath, JSON.stringify({ lead: lead.id, draft: draft.id, analysis: analysis.id }), "utf8");
    console.log("单机验收通过，模型试跑和回退、咨询进度、跟进时间、内容审核排期及分析转草稿。");
  } finally {
    provider.closeAllConnections();
    await new Promise((resolve) => provider.close(resolve));
  }

}

if (verify) await verifyPersisted();
else await verifyFeatures();
