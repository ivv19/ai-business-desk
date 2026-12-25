import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";

const base = new URL(process.env.DESK_QA_BASE_URL || "http://127.0.0.1:18103");
const password = process.env.DESK_QA_PASSWORD;
const readState = process.env.DESK_QA_PDF_VERIFY_STATE;
const fixtureDir = process.env.DESK_QA_PDF_FIXTURES;
const writeState = process.env.DESK_QA_PDF_SAVE_STATE;
const filename = "booking-notes.pdf";
const inquiry = "想问单人外景写真多少钱、原片怎么给、改期须提前多久？";
const pdfPaths = [
  { key: "raw-photos", title: "原片交付", page: 1 },
  { key: "reschedule", title: "改期须知", page: 2 },
];

assert(["127.0.0.1", "[::1]"].includes(base.hostname) && base.port && base.port !== "8080",
  "Run only against a dedicated loopback QA listener, away from the preview database");
assert(password, "Set DESK_QA_PASSWORD to the isolated instance password");
if (!readState) {
  assert(process.env.DESK_QA_ALLOW_WRITES === "1" && fixtureDir && writeState,
    "Set DESK_QA_ALLOW_WRITES=1, DESK_QA_PDF_FIXTURES, and DESK_QA_PDF_SAVE_STATE for the full run");
}

let cookie = "";
async function call(path, { body, status = 200, method = body === undefined ? "GET" : "POST" } = {}) {
  const headers = new Headers();
  if (cookie) headers.set("Cookie", cookie);
  const isForm = body instanceof FormData;
  if (body !== undefined && !isForm) headers.set("Content-Type", "application/json");
  const response = await fetch(new URL(path, base), {
    method, headers, body: isForm || body === undefined ? body : JSON.stringify(body),
    redirect: "error", signal: AbortSignal.timeout(15_000),
  });
  const result = await response.json();
  assert((Array.isArray(status) ? status : [status]).includes(response.status),
    `${method} ${path} returned ${response.status} ${result.code ?? ""} ${result.error ?? ""}`);
  if (path === "/api/login") cookie = response.headers.get("set-cookie").split(";", 1)[0];
  return result;
}

const example = (name) => readFile(new URL(`../examples/photographer/${name}`, import.meta.url));
const fixture = (name) => readFile(join(fixtureDir, name));
const setup = (segment = "") => `/api/owner/setup${segment ? `/${segment}` : ""}`;
const knowledge = "/api/owner/knowledge";
const publish = (doc, status = 200) => call(`${knowledge}/${doc.id}/publish`, { body: {}, status });
const replyPath = (leadID) => `/api/owner/leads/${leadID}/reply`;
const makeReply = async (leadID) =>
  (await call(replyPath(leadID), { body: { request_key: randomUUID() } })).draft;

async function upload(name, data, { visibility = "public", status = 201 } = {}) {
  const form = new FormData();
  const contentType = name.endsWith(".pdf") ? "application/pdf" : name.endsWith(".xlsx") ?
    "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" : "text/plain";
  form.set("file", new Blob([data], { type: contentType }), name);
  form.set("visibility", visibility);
  return call(`${knowledge}/upload`, { body: form, status });
}

function verifyPDF(doc, hours, status) {
  assert.equal(doc.filename, filename);
  assert.equal(doc.status, status);
  assert.equal(doc.visibility, "public");
  assert.deepEqual(doc.issues, []);
  assert.deepEqual(doc.pages.map((page) => page.page), [1, 2]);
  assert.match(doc.pages[0].text, /原片交付.*JPEG.*不提供\s*RAW/);
  assert.match(doc.pages[1].text, new RegExp(`改期须知.*至少\\s*${hours}\\s*小时`));
  assert.deepEqual(doc.facts.map(({ key, title, page }) => ({ key, title, page })), pdfPaths);
}

function verifyReply(draft, doc, hours) {
  assert.equal(draft.status, "pending_review");
  assert.equal(draft.basis_current, true);
  assert.match(draft.reply, /原片交付.*JPEG.*不提供\s*RAW/);
  assert.match(draft.reply, new RegExp(`改期须知.*至少\\s*${hours}\\s*小时`));
  assert.match(draft.reply, /599/);
  assert.doesNotMatch(draft.reply, /提供免费高清 TIFF|99\s*小时/);
  assert.ok(draft.references.some((ref) =>
    ref.filename === "price-list.xlsx" && ref.sheet === "外景价目" && ref.line === 2 && !ref.page));
  for (const fact of doc.facts) {
    const ref = draft.references.find((item) => item.fact_id === fact.id);
    assert.ok(ref, `Missing ${fact.key} citation`);
    assert.deepEqual(ref, {
      kind: "policy", title: fact.title, filename, page: fact.page, version: doc.version, fact_id: fact.id,
    });
  }
}

async function verifyPersisted(state) {
  const doc = (await call(knowledge)).find((item) => item.id === state.document_id);
  assert.ok(doc, "The same published document must survive a restart");
  assert.equal(doc.version, state.version);
  assert.equal(doc.published_at, state.published_at);
  verifyPDF(doc, state.hours, "published");
  assert.deepEqual(doc.pages, state.pages);
  const draft = (await call(replyPath(state.lead_id))).draft;
  assert.equal(draft.id, state.draft_id, "The pre-existing pending draft must survive a restart");
  verifyReply(draft, doc, state.hours);
  assert.deepEqual(draft.references, state.references);
  assert.equal(draft.reply, state.reply);
}

async function rejectFixture(name, expected, page) {
  const item = await upload(name, await fixture(name), { status: [201, 400, 422] });
  if (item.id) {
    assert.equal(item.status, "draft");
    assert.ok(item.issues.some((issue) => expected.test(issue.message) && (page === undefined || issue.page === page)),
      `${name}: ${JSON.stringify(item.issues)}`);
    assert.equal((await publish(item, 409)).code, "review_required");
  } else {
    assert.equal(item.code, "invalid_pdf");
    assert.match(item.error, expected);
    if (page !== undefined) assert.match(item.error, new RegExp(`第\\s*${page}\\s*页`));
    assert.ok(!(await call(knowledge)).some((doc) => doc.filename === name));
  }
}

async function fullRun() {
  assert.equal((await call(setup())).stage, "identity", "Use a fresh isolated QA database");
  const pdf = await example(filename);
  await upload(filename, pdf, { status: 409 });
  await call(setup("identity"), {
    method: "PUT", body: { identity_kind: "个人经营者", display_name: "小林外景摄影", business: "外景写真预约" },
  });
  const original = await upload(filename, pdf);
  verifyPDF(original, 24, "draft");
  await publish(original, 409);
  assert.equal((await call(setup("finish"), { body: {} })).stage, "ready");
  await call("/api/owner/service", {
    method: "PUT", body: { title: "个人外景摄影", summary: "先确认档期再拍摄", audience: "外景写真客户",
      deliverable: "拍摄和精修", price: "按审核后的价目", duration: 60 },
  });
  await call("/api/owner/service/publish", { body: {} });
  const lead = await call("/api/leads", {
    body: { request_key: randomUUID(), contact: "pdf-photo-qa@example.test", scenario: inquiry, preferred_time: "周六下午" },
    status: 201,
  });
  assert.doesNotMatch((await makeReply(lead.id)).reply, /JPEG|24\s*小时|599/);

  const md = await example("price-list.md");
  const txt = await example("booking-notes.txt");
  await publish(await upload("price-list.md", md));
  await publish(await upload("booking-notes.txt", txt));
  const legacy = await makeReply(lead.id);
  assert.match(legacy.reply, /599/);
  assert.match(legacy.reply, /JPEG/);
  assert.ok(legacy.references.some((ref) => ref.filename === "price-list.md" && ref.line > 0 && !ref.page));
  assert.ok(legacy.references.some((ref) => ref.filename === "booking-notes.txt" && ref.line > 0 && !ref.page));
  await publish(await upload("price-list.md", md, { visibility: "internal" }));
  await publish(await upload("booking-notes.txt", txt, { visibility: "internal" }));
  await publish(await upload("price-list.xlsx", await example("price-list.xlsx")));
  await publish(await upload("booking-internal.pdf", await fixture("cross-document-conflict.pdf"), { visibility: "internal" }));

  const first = await publish(original);
  verifyPDF(first, 24, "published");
  const oldDraft = await makeReply(lead.id);
  verifyReply(oldDraft, first, 24);
  const copiedRevision = await upload("booking-conflicting-copy.pdf", await fixture("revised.pdf"));
  const conflict = await publish(copiedRevision, 409);
  assert.equal(conflict.code, "policy_conflict");
  assert.match(conflict.error, /第\s*2\s*页/);
  assert.deepEqual((await call(replyPath(lead.id))).draft, oldDraft);

  await rejectFixture("scan.pdf", /扫描|没有.*文字|无.*文字|图片/);
  await rejectFixture("partial.pdf", /扫描|没有.*文字|无.*文字|图片/, 2);
  await rejectFixture("blank-page.pdf", /空白|没有.*文字|无.*文字/, 2);
  await rejectFixture("encrypted.pdf", /加密|密码/);
  await rejectFixture("unstructured.pdf", /模板|辨认|结构|格式|编号|条款/, 2);
  await rejectFixture("conflict.pdf", /重复|冲突|不一致/, 2);
  const broken = await upload("broken.pdf", Buffer.from("This is not a valid PDF."), { status: 400 });
  assert.equal(broken.code, "invalid_pdf");

  const next = await upload(filename, await fixture("revised.pdf"));
  assert.equal(next.version, first.version + 1);
  assert.equal((await upload(filename, await fixture("revised.pdf"))).id, next.id);
  verifyPDF(next, 48, "draft");
  assert.deepEqual((await call(replyPath(lead.id))).draft, oldDraft);
  const published = await publish(next);
  verifyPDF(published, 48, "published");
  assert.equal((await call(knowledge)).find((doc) => doc.id === first.id).status, "superseded");
  const stale = await call(replyPath(lead.id));
  assert.equal(stale.draft.id, oldDraft.id);
  assert.equal(stale.draft.basis_current, false);
  assert.deepEqual(stale.draft.actions, []);
  const denied = await call(`${replyPath(lead.id)}/approve`, {
    status: 409, body: { request_key: randomUUID(), draft_id: oldDraft.id, note: "隔离 PDF 验收" },
  });
  assert.equal(denied.code, "reply_stale");
  const draft = await makeReply(lead.id);
  verifyReply(draft, published, 48);
  assert.doesNotMatch(draft.reply, /24\s*小时/);
  const state = {
    lead_id: lead.id, draft_id: draft.id, document_id: published.id, version: published.version,
    published_at: published.published_at, hours: 48, pages: published.pages, references: draft.references, reply: draft.reply,
  };
  await verifyPersisted(state);
  await writeFile(writeState, JSON.stringify(state, null, 2) + "\n", "utf8");
  return {
    passed: true, mode: "full", state: writeState,
    checks: ["设置权限与待审", "PDF 双页精确出处", "扫描、加密、空页、混合页、结构及冲突拦截",
      "PDF 改版和旧回复拦截", "内部规则隔离", "Excel、Markdown、TXT 回归"],
  };
}

await call("/api/login", { body: { password } });
if (readState) {
  await verifyPersisted(JSON.parse(await readFile(readState, "utf8")));
  console.log(JSON.stringify({ passed: true, mode: "verify_persisted", checks: ["已发布 PDF、两页出处、原待审草稿"] }, null, 2));
} else {
  console.log(JSON.stringify(await fullRun(), null, 2));
}
