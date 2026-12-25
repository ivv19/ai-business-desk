"use strict";

const byID = (id) => document.getElementById(id);
const workspace = byID("workspace");
const login = byID("login");
const setup = byID("setup");
const sourceNames = {
  unknown: "未知", web: "服务页咨询", douyin: "抖音", xiaohongshu: "小红书",
  wechat: "微信", qq: "QQ", referral: "转介绍", ai: "AI 引荐", other: "其他", wechat_video: "微信视频号",
  manual: "手工录入", website: "服务页咨询", search: "自然搜索", invite: "团队邀请", content: "运营内容"
};
const evidenceNames = { unknown: "未知", self_reported: "用户提供", operator_recorded: "人工登记" };
const contentEvidenceNames = { unknown: "依据不明", self_reported: "来访者提供（未核验）", visitor_provided: "来访者提供（未核验）", operator_recorded: "经营者记录" };
const statusNames = {
  new: "待处理", pending: "待处理", qualified: "有效咨询", needs_info: "待补充",
  handoff: "待人工", scheduled: "已预约", booked: "已预约", confirmed: "已预约", completed: "已交付",
  delivered: "已交付", cancelled: "已取消", canceled: "已取消", closed: "已结束"
};
const pilotNames = { none: "未邀请", invited: "已邀请", accepted: "已接受", declined: "已拒绝", active: "已启用", activated: "已启用" };
const eventNames = {
  lead_created: "收到线索", created: "收到线索", submitted: "收到线索", create: "收到线索",
  qualify: "标记为有效", needs_info: "标记待补充", handoff: "转人工", resume: "恢复跟进", assign: "分配负责人",
  schedule: "确认预约", cancel: "取消预约", complete: "记录交付", invite: "记录试用邀请", accept: "记录接受试用",
  decline: "记录拒绝试用", activate: "记录试用启用", payment: "登记实收", close: "结束线索", link_channel: "登记后续渠道",
  attribute_content: "关联内容", reply_drafted: "生成待审回复", reply_approved: "批准回复",
  reply_handoff: "回复交给本人", followup_drafted: "生成跟进建议", followup_cancelled: "撤销跟进建议",
  followup_callback_requested: "记录约定回访", followup_quote_sent: "记录已发报价",
  followup_customer_reply: "记录客户新回复", followup_do_not_contact: "停止联系",
  followup_dismissed: "本轮不跟进", followup_sent_manually: "已由本人跟进",
  inbox_paused: "暂停助手接待", inbox_resumed: "恢复助手接待", inbox_reply_sent_manually: "记录已在原渠道发送",
  wechat_paused: "暂停微信助手", wechat_resumed: "恢复微信助手", wechat_operator: "微信人工回复",
  wechat_queued: "微信回复待发送", wechat_accepted: "微信客服已受理", wechat_failed: "微信回复发送失败",
  wechat_uncertain: "微信回复结果待核实", wechat_cancelled: "微信回复发送取消"
};
const contentNames = { draft: "草稿", approved: "已批准", published: "已登记发布" };
const state = { view: "", leadID: "", content: [], contentID: "" };
const completed = new Set(["completed", "delivered"]);
const scheduled = new Set(["scheduled", "booked", "confirmed"]);
const calendar = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hourCycle: "h23", timeZone: "Asia/Shanghai"
});
const currency = new Intl.NumberFormat("zh-CN", { style: "currency", currency: "CNY" });
let actionTarget;
let serviceDraftExists = false;
let setupData = {};
let setupTrialScene = "";
let setupCustomQuestion = "";
let trial = null;
let knowledgeVersion = 0;
let followupVersion = 0;
let contentPlans = [];
let contentAnalysisID = "";
const bodyKeys = new WeakMap();

function el(tag, text = "", className = "") {
  const node = document.createElement(tag);
  if (text !== "") node.textContent = String(text);
  if (className) node.className = className;
  return node;
}

function setNotice(node, text = "", isError = false) {
  node.textContent = text;
  node.dataset.error = String(isError);
  node.hidden = !text;
}

function notify(text = "", isError = false) {
  setNotice(byID("desk-notice"), text, isError);
}

function loginScreen() {
  window.resetGraphicStudio?.();
  window.CustomerInbox?.stop(true);
  window.CustomerDirectory?.reset();
  window.BusinessCalendar?.reset();
  window.Outreach?.reset();
  workspace.hidden = true;
  setup.hidden = true;
  login.hidden = false;
  byID("retry-setup").hidden = true;
  state.view = "";
  state.leadID = "";
  state.content = [];
  state.contentID = "";
  byID("customer-operations").open = false;
  byID("consult-grid").dataset.panel = "list";
  renderSummary(null);
  setupData = {};
  clearTrial();
  knowledgeVersion++;
  byID("setup-identity-form").reset();
  resetSetupTrial();
  byID("knowledge-form").reset();
  byID("knowledge-list").replaceChildren();
  setNotice(byID("knowledge-status"));
  byID("knowledge-search-panel").open = false;
  byID("knowledge-search-form").reset();
  byID("knowledge-search-result").replaceChildren();
  byID("progress-panel").open = false;
  byID("progress-form").reset();
  setNotice(byID("progress-form").querySelector(".notice"));
  byID("progress-result").replaceChildren();
  followupVersion++;
  byID("followup-panel").open = false;
  byID("followup-schedule-form").reset();
  byID("followup-schedule-status").textContent = "";
  byID("followup-list").replaceChildren();
  setNotice(byID("followup-notice"));
  byID("content-list").replaceChildren();
  byID("content-detail").replaceChildren();
  contentPlans = [];
  byID("content-plan-form").reset();
  byID("content-queue").replaceChildren();
  byID("content-plan-panel").open = false;
  byID("content-queue-panel").open = false;
  byID("content-analysis-panel").open = false;
  byID("content-analysis-form").reset();
  byID("content-analysis-list").replaceChildren();
  contentAnalysisID = "";
  byID("service-form").reset();
  byID("service-public").replaceChildren();
  for (const dialog of document.querySelectorAll("dialog[open]")) dialog.close();
}

async function request(path, method = "GET", data) {
  const multipart = data instanceof FormData;
  const response = await fetch(path, {
    method,
    cache: "no-store",
    headers: data !== undefined && !multipart ? { "Content-Type": "application/json" } : undefined,
    body: multipart ? data : data !== undefined ? JSON.stringify(data) : undefined
  });
  const parsed = response.status === 204 ? null : await response.json().catch(() => null);
  if (response.ok) return parsed;
  if (response.status === 401 && (!workspace.hidden || !setup.hidden)) {
    loginScreen();
    setNotice(byID("login-error"), "登录已失效，请重新登录。", true);
  }
  throw Object.assign(new Error(parsed?.error || "操作失败，请稍后重试。"), { status: response.status });
}

function requestBody(form, data) {
  const saved = bodyKeys.get(form);
  const serialized = JSON.stringify(data);
  if (saved?.serialized === serialized) return { ...data, request_key: saved.key };
  const random = crypto.getRandomValues(new Uint8Array(16));
  const key = Array.from(random, (value) => value.toString(16).padStart(2, "0")).join("");
  bodyKeys.set(form, { key, serialized });
  return { ...data, request_key: key };
}

function formValues(form) {
  return Object.fromEntries(new FormData(form));
}

function bindForm(form, job, failure = (error) => notify(error.message, true)) {
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    const button = form.querySelector("button[type=submit]");
    if (button.disabled) return;
    const message = form.querySelector(".notice");
    if (message) setNotice(message);
    button.disabled = true;
    try {
      await job(form, formValues(form));
      bodyKeys.delete(form);
    } catch (error) {
      if (message) setNotice(message, error.message, true);
      else failure(error);
    } finally {
      button.disabled = false;
    }
  });
}

function button(text, action, className = "secondary") {
  const node = el("button", text, className);
  node.type = "button";
  node.addEventListener("click", action);
  return node;
}

function badge(text, marker = "") {
  return el("span", text, marker ? "badge " + marker : "badge");
}

function label(name, field) {
  const node = el("label", name);
  node.append(field);
  return node;
}

function field(name, type, required = false, maxLength) {
  const node = el(type === "textarea" ? "textarea" : "input");
  node.name = name;
  node.required = required;
  if (type === "textarea") node.rows = 3;
  else node.type = type;
  if (maxLength) node.maxLength = maxLength;
  return node;
}

function options(select, collection, values = Object.keys(collection)) {
  for (const value of values) {
    const option = el("option", collection[value]);
    option.value = value;
    select.append(option);
  }
}

function formatDate(value) {
  if (!value) return "—";
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return String(value);
  const parts = Object.fromEntries(calendar.formatToParts(date).map(({ type, value: part }) => [type, part]));
  return parts.month + "-" + parts.day + " " + parts.hour + ":" + parts.minute;
}

function localTimeValue(value) {
  const timestamp = Date.parse(value);
  return Number.isFinite(timestamp) ? new Date(timestamp + 8 * 3600000).toISOString().slice(0, 16) : "";
}

function summarize(name, value) {
  return value ? el("p", name + " " + value, "preserve") : null;
}

function block(title, items) {
  const node = el("section", "", "info-block");
  node.append(el("h3", title), ...items.filter(Boolean));
  return node;
}

async function openFollowupLead(id) {
  if (!id) return;
  if (state.view !== "leads") await switchView("leads");
  if (state.view === "leads") await window.CustomerInbox?.showConversation(id);
}

function rehearsalButton(question, { isCurrent, open, feedback, beforeCreate, controls = [] }) {
  const createAttempt = {};
  const draftAttempt = {};
  const input = { contact: "演练客户", scenario: question, source: "manual", is_test: true };
  return button("带到工作台演练", async (event) => {
    const control = event.currentTarget;
    const enabledControls = [control, ...controls.filter((item) => !item.disabled)];
    if (control.disabled || !isCurrent()) return;
    enabledControls.forEach((item) => { item.disabled = true; });
    setNotice(feedback, "正在准备演练咨询…");
    try {
      await beforeCreate?.();
      if (!isCurrent()) return;
      const lead = await request("/api/owner/leads", "POST", requestBody(createAttempt, input));
      if (!isCurrent()) return;
      let draftReady = true;
      try {
        const path = "/api/owner/leads/" + encodeURIComponent(lead.id) + "/reply";
        await request(path, "POST", requestBody(draftAttempt, {}));
      } catch (error) {
        if (error.status === 401) throw error;
        draftReady = false;
      }
      if (!isCurrent()) return;
      setNotice(feedback);
      await open();
      window.CustomerInbox?.refresh();
      await openFollowupLead(lead.id);
      if (state.view === "leads" && state.leadID === lead.id) {
        notify(draftReady ? "已打开演练咨询。请在会话里查看助手的处理建议。" :
          "已打开演练咨询。草稿暂未生成，可在会话中点「让助手拟回复」。");
      }
    } catch (error) {
      if (isCurrent()) {
        const message = error instanceof TypeError ? "连接中断，请再点一次「带到工作台演练」。" : error.message;
        setNotice(feedback, message, true);
      }
    } finally {
      enabledControls.forEach((item) => { item.disabled = false; });
    }
  }, "primary");
}

async function switchView(view) {
  if (!["leads", "customers", "outreach", "calendar", "service", "content", "knowledge"].includes(view)) return;
  if (view !== "leads") window.CustomerInbox?.stop();
  state.view = view;
  notify();
  for (const item of document.querySelectorAll("button[data-view]")) {
    const active = item.dataset.view === view;
    if (active) item.setAttribute("aria-current", "page");
    else item.removeAttribute("aria-current");
    byID("view-" + item.dataset.view).hidden = !active;
  }
  try {
    if (view === "leads") window.CustomerInbox?.start();
    if (view === "customers") await window.CustomerDirectory?.load();
    if (view === "outreach") await window.Outreach?.load();
    if (view === "calendar") await window.BusinessCalendar?.load();
    if (view === "service") await loadService();
    if (view === "content") await loadContent();
    if (view === "knowledge") await mountKnowledge("desk-knowledge");
  } catch (error) {
    if (state.view === view) notify(error.message, true);
  }
}

function openWorkbench(view = "leads") {
  login.hidden = true;
  setup.hidden = true;
  workspace.hidden = false;
  return switchView(view);
}

async function enter() {
  setupData = await request("/api/owner/setup");
  if (setupData.stage === "ready") return openWorkbench();
  if (!["identity", "setup"].includes(setupData.stage)) throw new Error("无法识别初始设置状态。");
  showSetup(setupData.stage === "setup" ? 2 : 1);
}

async function enterAfterLogin() {
  const retry = byID("retry-setup");
  retry.disabled = true;
  retry.hidden = true;
  setNotice(byID("login-error"));
  try {
    await enter();
  } catch (error) {
    if (error.status === 401) {
      loginScreen();
      setNotice(byID("login-error"), "登录已失效，请重新登录。", true);
      return;
    }
    setNotice(byID("login-error"), "已登录，暂时无法读取初始设置。请重试。", true);
    retry.hidden = false;
  } finally {
    retry.disabled = false;
  }
}

function canOpenWorkbench() {
  return setupData.stage === "ready" || setupData.can_open_workbench === true;
}

const configFieldNames = {
  title: "服务名称", summary: "服务说明", audience: "适合谁",
  deliverable: "交付内容", price: "费用说明", duration: "时长（分钟）"
};

const setupTrialPresets = {
  photography: { keywords: /摄影|摄像|写真|约拍|跟拍|拍摄/, service: "个人外景写真",
    deliverable: "拍摄后提供精修照片，原片是否包含需确认。",
    questions: [["询价和约档", "周六下午能约拍吗？外景写真怎么收费？"], ["原片和改期", "拍完会给原片吗？如果下雨能改期吗？"]] },
  creative: { keywords: /设计|剪辑|插画|创意接单/, service: "短视频剪辑",
    deliverable: "提交一版成片供确认。素材齐全后再确认交付时间。",
    questions: [["制作报价", "剪一条短视频怎么收费？"], ["素材和交付", "做一条视频要准备哪些素材，多久能交付？"]] },
  retail: { keywords: /零售|电商|网店|商品|发货/, service: "生活用品选购",
    deliverable: "确认款式、数量和收货地区后，再查看库存及发货时间。",
    questions: [["款式价格", "不同款式怎么收费？"], ["库存和发货", "我想买两件，有现货吗，什么时候可以发货？"]] },
  local_service: { keywords: /门店|到家|上门|美容|洗护|维修/, service: "上门清洁",
    deliverable: "先确认服务范围与房屋面积，再安排合适的时段。",
    questions: [["预约上门", "可以预约周六下午上门吗？"], ["费用和准备", "怎么收费，上门之前需要做什么准备？"]] },
  professional: { keywords: /咨询|顾问|诊断|律师|会计/, service: "一对一咨询",
    deliverable: "先梳理要解决的问题，再明确咨询范围和下一步。",
    questions: [["咨询报价", "第一次咨询怎么收费？"], ["预约咨询", "可以先约个时间聊吗？需要准备什么资料？"]] },
  education: { keywords: /课程|教培|培训|家教|练习/, service: "入门体验课",
    deliverable: "了解学习基础和目标后，建议合适的课程。",
    questions: [["适合谁和学费", "这门体验课适合零基础吗，费用多少？"], ["预约了解课程", "可以先约时间了解课程内容吗？"]] },
  business_service: { keywords: /企业|商家|商户|运营|代办/, service: "商家运营支持",
    deliverable: "沟通业务目标和工作量后，确认合作范围和交付内容。",
    questions: [["合作流程和费用", "合作流程和费用是怎样的？"], ["预约沟通", "我想约个时间聊聊，我们要准备什么？"]] },
  other: { service: "预约了解服务", deliverable: "先确认需求，再约定服务内容和交付时间。",
    questions: [["流程和费用", "我想了解服务流程和费用。"], ["预约沟通", "可以约个时间谈一下吗？"]] }
};

function setupBusinessFields(business) {
  const options = byID("setup-identity-form").elements.business_scene.options;
  for (const option of options) {
    if (!option.value) continue;
    const label = option.textContent;
    if (business === label) return { scene: option.value, note: "" };
    if (business.startsWith(label + "｜")) return { scene: option.value, note: business.slice(label.length + 1) };
  }
  const guessed = Object.entries(setupTrialPresets).find(([, sample]) => sample.keywords?.test(business));
  return { scene: business ? guessed?.[0] || "other" : "", note: business };
}

function setupBusinessValue(form, scene, note) {
  const previous = setupData.identity?.business ?? "";
  const existing = setupBusinessFields(previous);
  const trimmed = note.trim();
  if (previous && scene === existing.scene && trimmed === existing.note) return previous;
  const label = form.elements.business_scene.selectedOptions[0].textContent;
  const value = trimmed ? label + "｜" + trimmed : label;
  if (Array.from(value).length > 240) throw new Error("业务补充过长，请缩短后再保存。");
  return value;
}

function applySetupTrialSample() {
  const form = byID("setup-trial-form");
  const custom = form.elements.question_mode.value === "custom";
  form.elements.task.value = custom ? setupCustomQuestion : byID("setup-trial-sample").value;
  form.elements.task.readOnly = !custom;
  form.elements.task.required = custom;
  byID("setup-trial-own").hidden = !custom;
  byID("setup-trial-example").hidden = custom;
  byID("setup-trial-question").textContent = byID("setup-trial-sample").value;
  clearTrial();
  setNotice(form.querySelector(".notice"));
}

function prepareSetupTrial() {
  const scene = setupBusinessFields(setupData.identity?.business ?? "").scene || "other";
  if (setupTrialScene === scene) return;
  resetSetupTrial();
  setupTrialScene = scene;
  const preset = setupTrialPresets[scene];
  byID("setup-trial-sample").replaceChildren(
    ...preset.questions.map(([label, question]) => new Option(label, question))
  );
  byID("setup-trial-form").elements.business_notes.value = [
    "服务名称：" + preset.service,
    "交付内容：" + preset.deliverable,
    "报价方式：需求确认后报价"
  ].join("\n");
  applySetupTrialSample();
}

function resetSetupTrial() {
  setupTrialScene = "";
  setupCustomQuestion = "";
  byID("setup-trial-form").reset();
  byID("setup-trial-edit").open = false;
  byID("setup-knowledge-panel").open = false;
}

function showSetup(step) {
  window.CustomerInbox?.stop();
  login.hidden = true;
  workspace.hidden = true;
  setup.hidden = false;
  state.view = "setup";
  setNotice(byID("setup-notice"));
  byID("setup-step-one").hidden = step !== 1;
  byID("setup-step-two").hidden = step !== 2;
  byID("setup-open-existing").hidden = step !== 1 || !canOpenWorkbench();
  byID("setup-knowledge-note").hidden = step !== 2 || canOpenWorkbench();
  if (step === 1) {
    const form = byID("setup-identity-form");
    const identityKind = setupData.identity?.identity_kind ?? "";
    if (identityKind && !Array.from(form.elements.identity_kind.options).some(({ value }) => value === identityKind)) {
      form.elements.identity_kind.add(new Option(identityKind, identityKind));
    }
    for (const name of ["identity_kind", "display_name"]) {
      form.elements[name].value = setupData.identity?.[name] ?? "";
    }
    const { scene, note } = setupBusinessFields(setupData.identity?.business ?? "");
    form.elements.business_scene.value = scene;
    form.elements.business_note.value = note;
  } else {
    prepareSetupTrial();
    renderConfigDraft();
    mountKnowledge("setup-knowledge").catch((error) => setNotice(byID("knowledge-status"), error.message, true));
  }
  byID(step === 1 ? "setup-step-one" : "setup-step-two").querySelector("h1").focus();
}

function clearTrial() {
  trial = null;
  byID("setup-trial-heading").textContent = "先试一条客户消息";
  byID("setup-trial-form").hidden = false;
  const result = byID("setup-trial-result");
  result.hidden = true;
  result.replaceChildren();
  updateSetupCompletion();
}

function updateSetupCompletion() {
  const tried = trial !== null || Object.keys(setupData.config_draft || {}).length > 0;
  byID("setup-finish").hidden = !tried;
  byID("setup-skip").hidden = tried;
}

function renderConfigDraft() {
  const draft = byID("setup-config-draft");
  const fields = Object.entries(setupData.config_draft || {}).filter(([key]) => Object.hasOwn(configFieldNames, key));
  draft.replaceChildren();
  draft.hidden = fields.length === 0;
  updateSetupCompletion();
  if (draft.hidden) return;
  draft.append(
    el("h2", "已确认的配置草稿"),
    el("p", "在「服务」页可载入这些字段，再确认保存或发布。", "hint"),
    ...fields.map(([key, value]) => summarize(configFieldNames[key], value)).filter(Boolean)
  );
}

function showTrial(result, input) {
  const current = { input, token: result.trial_token };
  trial = current;
  updateSetupCompletion();
  const holder = byID("setup-trial-result");
  const heading = byID("setup-trial-heading");
  heading.textContent = "试答结果";
  holder.replaceChildren(
    el("p", "客户问 · " + input.task, "setup-example-question preserve"),
    el("p", result.message || "", "preserve")
  );
  if (result.model_analysis) {
    const labels = { price: "询价", service_question: "服务问题", availability: "查询档期", book: "预约",
      reschedule: "改期", cancel: "取消", raw_files: "原片", human_handoff: "人工接管", unknown: "待补充",
      camera_anxiety: "镜头紧张", photo_outcome: "拍摄效果", retouching: "修图偏好", product_photo: "商品卖点" };
    const topics = el("ul", "", "review-list");
    for (const item of result.model_analysis.topics || []) {
      topics.append(el("li", (labels[item.intent] || item.intent) + (item.evidence ? " · " + item.evidence : ""), "preserve"));
    }
    holder.append(block("模型识别结果", [topics]));
  } else if (result.model_status === "rule_only") {
    holder.append(el("p", "这条咨询按本地规则交给经营者核对。", "hint"));
  } else if (result.model_status) {
    const fallbackReasons = { disabled: "当前没有配置模型", timeout: "模型响应超时", unknown: "模型未能确认意图",
      invalid_output: "模型返回未通过校验", refused: "模型无法处理这条输入" };
    holder.append(el("p", (fallbackReasons[result.model_status] || "模型当前不可用") + "，已按本地规则继续。", "hint"));
  }
  const feedback = el("p", "", "notice");
  feedback.hidden = true;
  feedback.setAttribute("role", "status");
  const edit = button("修改问题", () => {
    clearTrial();
    setNotice(byID("setup-notice"));
    const form = byID("setup-trial-form");
    (form.elements.question_mode.value === "custom" ? form.elements.task : byID("setup-trial-sample")).focus();
  });
  const isCurrent = () => trial === current && state.view === "setup" && !byID("setup-step-two").hidden;
  const rehearse = rehearsalButton(input.task, {
    isCurrent,
    feedback,
    controls: [edit, ...["setup-finish", "setup-back", "setup-open-existing"].map(byID)],
    beforeCreate: async () => {
      if (setupData.stage === "ready") return;
      const saved = await request("/api/owner/setup/finish", "POST", {});
      if (isCurrent()) setupData = saved;
    },
    open: () => {
      clearTrial();
      resetSetupTrial();
      return openWorkbench();
    }
  });
  const actions = el("div", "", "actions setup-primary-actions");
  actions.append(rehearse, edit);
  holder.append(actions, el("p", "演练咨询会标为测试。", "hint"), feedback);
  byID("setup-trial-form").hidden = true;
  holder.hidden = false;
  heading.focus();
  const fields = Array.isArray(result.fields) ? result.fields : [];
  if (!fields.length) return;
  const options = el("details", "", "setup-disclosure");
  const form = el("form");
  form.append(el("p", "只勾选你确认的字段。", "hint"));
  for (const item of fields) {
    if (!Object.hasOwn(configFieldNames, item.key)) continue;
    const check = field("selected", "checkbox");
    check.value = item.key;
    const row = el("label", "", "check");
    row.append(check, el("span", configFieldNames[item.key] + " " + item.value, "preserve"));
    form.append(row);
    if (item.source) form.append(el("small", "来源 " + item.source, "preserve"));
  }
  const submit = el("button", "保存所选字段到草稿", "secondary");
  submit.type = "submit";
  submit.disabled = true;
  form.append(submit, el("p", "", "notice"));
  const error = form.querySelector(".notice");
  error.hidden = true;
  error.setAttribute("role", "alert");
  form.addEventListener("change", () => {
    submit.disabled = form.querySelectorAll("input:checked").length === 0;
  });
  bindForm(form, async () => {
    if (trial?.input !== input) return;
    const current = trial;
    const selected = new FormData(form).getAll("selected");
    if (!selected.length) return;
    const saved = await request("/api/owner/setup/apply", "POST", { ...input, trial_token: current.token, selected });
    if (trial !== current) return;
    setupData = { ...setupData, ...saved };
    renderConfigDraft();
    setNotice(byID("setup-notice"), "所选字段已保存为配置草稿。");
  });
  options.append(el("summary", "将字段带入服务草稿"), form);
  holder.append(options);
}

async function finishSetup() {
  const controls = [byID("setup-finish"), byID("setup-skip")];
  controls.forEach((control) => { control.disabled = true; });
  try {
    setupData = await request("/api/owner/setup/finish", "POST", {});
    clearTrial();
    resetSetupTrial();
    await openWorkbench();
    notify("设置已完成。可在「服务」选择载入配置草稿，或到「知识库」核对并发布资料。");
  } catch (error) {
    setNotice(byID("setup-notice"), error.message, true);
  } finally {
    controls.forEach((control) => { control.disabled = false; });
  }
}

async function mountKnowledge(host) {
  const tools = byID("knowledge-tools");
  const list = byID("knowledge-list");
  const loading = el("p", "正在读取资料…", "hint");
  list.replaceChildren(loading);
  setNotice(byID("knowledge-status"));
  byID(host).append(tools);
  tools.hidden = false;
  try {
    await loadKnowledge();
  } catch (error) {
    if (list.contains(loading)) loading.remove();
    throw error;
  }
}

function knowledgeLocation(entry) {
  if (entry.page) return "第 " + entry.page + " 页";
  if (!entry.line) return entry.sheet || "";
  return (entry.sheet ? "「" + entry.sheet + "」" : "原文") + "第 " + entry.line + " 行";
}

async function loadKnowledge(highlight) {
  const version = ++knowledgeVersion;
  const documents = await request("/api/owner/knowledge");
  if (version !== knowledgeVersion || !["knowledge", "setup"].includes(state.view)) return;
  const list = byID("knowledge-list");
  const opened = new Set(Array.from(list.querySelectorAll(".knowledge-document[open]"), (element) => element.dataset.documentID));
  if (highlight) opened.add(highlight);
  list.replaceChildren();
  if (!documents.length) {
    list.append(el("p", "暂无资料。上传价目表或预约须知后，在这里检查解析结果。", "empty"));
    return;
  }
  for (const record of documents) {
    const section = el("details", "", "knowledge-document");
    section.dataset.documentID = record.id;
    section.open = opened.has(record.id);
    const statuses = { draft: "待确认", published: "已发布", superseded: "已替换" };
    section.append(el("summary", record.filename + " · 版本 " + record.version + " · " + (statuses[record.status] ?? record.status)));
    const visibility = record.visibility !== "public" ? "仅经营者可见" :
      record.status === "published" ? "可用于对外接待" :
      record.status === "superseded" ? "已替换，不再用于接待" : "确认发布后可用于对外接待";
    section.append(el("p", visibility, "hint"));
    for (const fact of record.facts ?? []) {
      const title = fact.kind === "package" ? fact.title + " · " + currency.format(fact.price_minor / 100) : fact.title;
      section.append(block(title, [
        summarize("适用条件", fact.applicability),
        el("p", fact.text || "", "preserve"),
        el("small", knowledgeLocation(fact))
      ]));
    }
    const issues = record.issues ?? [];
    if (issues.length) {
      const issueList = el("ul", "", "review-list");
      for (const issue of issues) issueList.append(el("li", [knowledgeLocation(issue), issue.message].filter(Boolean).join(" · ")));
      section.append(block("待确认项", [issueList, el("p", "请修改文件后重新上传同名版本。", "hint")]));
    }
    if (record.pages?.length) {
      const source = el("details", "", "info-block");
      source.append(el("summary", "查看逐页提取内容"));
      for (const page of record.pages) {
        const text = page.text ? el("p", page.text, "preserve") : el("p", "该页未提取到可读文字。", "hint");
        source.append(block(knowledgeLocation(page), [text]));
      }
      section.append(source);
    } else if (record.source_text) {
      const source = el("details", "", "info-block");
      const label = record.filename.toLowerCase().endsWith(".xlsx") ? "查看表格提取内容" : "查看原文";
      source.append(el("summary", label), el("p", record.source_text, "preserve"));
      section.append(source);
    }
    if (canOpenWorkbench() && record.status === "draft" && issues.length === 0 && (record.facts?.length ?? 0) > 0) {
      const publish = button("确认发布", async () => {
        publish.disabled = true;
        try {
          await request("/api/owner/knowledge/" + encodeURIComponent(record.id) + "/publish", "POST", {});
          setNotice(byID("knowledge-status"), "已确认发布该版本。");
          await loadKnowledge(record.id);
        } catch (error) {
          setNotice(byID("knowledge-status"), error.message, true);
        } finally {
          publish.disabled = false;
        }
      }, "primary");
      section.append(publish);
    }
    list.append(section);
  }
}

function renderSummary(summary) {
  byID("pending-count").textContent = summary?.pending ?? "—";
  byID("scheduled-count").textContent = summary?.scheduled ?? "—";
  byID("complete-count").textContent = summary?.completed ?? "—";
}

function renderProgress(result) {
  const container = byID("progress-result");
  container.replaceChildren(el("p", result.message, "preserve"));
  for (const item of result.items || []) {
    const contact = window.CustomerInbox?.contactName(item.lead_id);
    const events = (item.events || []).map((event) => {
      const label = eventNames[event.action] || event.action;
      return el("li", formatDate(event.occurred_at) + " · " + label);
    });
    const history = el("ul", "", "review-list");
    history.append(...events);
    container.append(block(contact || "咨询 " + item.lead_id.slice(0, 8), [
      summarize("状态", statusNames[item.status] || item.status),
      summarize("预约时间", item.scheduled_at && formatDate(item.scheduled_at)),
      summarize("下一步", item.next_step_label),
      history.children.length ? history : null,
      button("打开客户咨询", () => openFollowupLead(item.lead_id).catch((error) => notify(error.message, true)))
    ]));
  }
}

async function loadFollowups(scan = false) {
  const version = ++followupVersion;
  const notice = byID("followup-notice");
  const control = byID("scan-followups");
  const list = byID("followup-list");
  const path = "/api/owner/followups";
  setNotice(notice, "正在读取跟进建议。");
  try {
    const result = scan
      ? await request(path + "/scan", "POST", requestBody(control, {}))
      : await request(path);
    if (scan) bodyKeys.delete(control);
    if (version !== followupVersion || workspace.hidden || !byID("followup-panel").open) return;
    const items = result.items || [];
    list.replaceChildren(...items.map((item) => block(item.contact || item.lead_id, [
      summarize("入选理由", ({ callback_due: "客户约定的回访时间已到",
        quote_unanswered: "已发报价满 48 小时，客户尚未回复" })[item.reason] || item.reason),
      summarize("原始记录", item.evidence),
      summarize("记录时间", formatDate(item.evidence_at)),
      summarize("跟进话术", item.draft),
      button("打开客户咨询", () => openFollowupLead(item.lead_id).catch((error) => notify(error.message, true))),
      button("本轮不跟进", async (event) => {
        const control = event.currentTarget;
        control.disabled = true;
        try {
          await request(path + "/" + encodeURIComponent(item.id) + "/dismiss", "POST", requestBody(control, {}));
          if (state.leadID === item.lead_id) await window.CustomerInbox?.refreshConversation(item.lead_id);
          await loadFollowups();
        } catch (error) {
          setNotice(notice, error.message, true);
        } finally {
          control.disabled = false;
        }
      }),
      followupSentForm(item)
    ])));
    setNotice(notice, items.length ? "" : "目前没有待跟进建议。");
  } catch (error) {
    if (version === followupVersion && !workspace.hidden) {
      list.replaceChildren();
      setNotice(notice, error.message, true);
    }
  }
}

function renderFollowupSchedule(schedule) {
  const form = byID("followup-schedule-form");
  form.elements.enabled.checked = schedule.enabled;
  form.elements.local_time.value = schedule.local_time;
  byID("followup-schedule-status").textContent =
    schedule.next_run_at ? "下次检查 " + formatDate(schedule.next_run_at) : "自动检查已停用";
}

function followupSentForm(item) {
  const details = el("details");
  const form = el("form");
  const note = field("note", "textarea", true, 1500);
  const submit = el("button", "保存发送记录", "secondary");
  submit.type = "submit";
  const status = el("p", "", "notice");
  status.setAttribute("role", "status");
  status.hidden = true;
  form.append(label("实际发送的内容或记录", note), submit, status);
  details.append(el("summary", "我已在原渠道跟进"), form);
  bindForm(form, async (_, data) => {
    await request("/api/owner/followups/" + encodeURIComponent(item.id) + "/mark-sent",
      "POST", requestBody(form, data));
    if (state.leadID === item.lead_id) await window.CustomerInbox?.refreshConversation(item.lead_id);
    await loadFollowups();
  });
  return details;
}

function followupEventForm(lead) {
  const form = el("form");
  const kind = el("select");
  kind.name = "kind";
  options(kind, {
    callback_requested: "客户约了回访时间", quote_sent: "我已在原渠道发出报价",
    customer_reply: "客户发来了新消息", do_not_contact: "客户要求停止联系"
  });
  const note = field("note", "textarea", true, 1500);
  const due = field("due_at", "datetime-local");
  const occurred = field("occurred_at", "datetime-local");
  const dueLabel = label("约定回访时间（北京时间）", due);
  const timeLabel = label("实际发生时间（北京时间，留空为现在）", occurred);
  const submit = el("button", "保存记录", "secondary");
  submit.type = "submit";
  const message = el("p", "", "notice");
  message.setAttribute("role", "status");
  message.hidden = true;
  const refresh = () => {
    due.required = kind.value === "callback_requested";
    due.disabled = !due.required;
    dueLabel.hidden = !due.required;
    occurred.disabled = kind.value === "do_not_contact";
    timeLabel.hidden = occurred.disabled;
    note.placeholder = ({
      callback_requested: "客户原话，如「周五下午再问我一下」",
      quote_sent: "已经发给客户的报价原文或记录",
      customer_reply: "客户发来的消息原文",
      do_not_contact: "客户原话或停止联系的原因"
    })[kind.value];
  };
  kind.addEventListener("change", refresh);
  refresh();
  form.append(label("发生了什么", kind), label("记录依据", note), dueLabel, timeLabel, submit, message);
  bindForm(form, async (_, data) => {
    for (const key of ["due_at", "occurred_at"]) {
      if (data[key]) data[key] = new Date(data[key] + "+08:00").toISOString();
      else delete data[key];
    }
    await request("/api/owner/leads/" + encodeURIComponent(lead.id) + "/followup-events",
      "POST", requestBody(form, data));
    form.reset();
    refresh();
    form.closest("details").open = false;
    window.CustomerInbox?.refresh();
    if (state.view === "leads" && state.leadID === lead.id) {
      await loadConsultContext(lead.id, { force: true });
      if (state.view === "leads" && state.leadID === lead.id) notify("客户动向已记录。");
    }
    if (byID("followup-panel").open) await loadFollowups();
  });
  return form;
}

function availableActions(lead) {
  const status = lead.status;
  const pilot = lead.pilot_status || "none";
  const actions = ["assign", "link_channel"];
  if (status === "new" || status === "pending" || status === "needs_info" || status === "handoff") actions.push("qualify");
  if (status === "new" || status === "pending" || status === "qualified") actions.push("needs_info", "handoff");
  if (status === "needs_info" || status === "handoff") actions.push("resume");
  if (status === "qualified" || status === "cancelled" || status === "canceled") actions.push("schedule");
  if (scheduled.has(status)) actions.push("complete", "cancel");
  if (!scheduled.has(status) && !completed.has(status) && status !== "closed") actions.push("close");
  if (completed.has(status) && (pilot === "none" || pilot === "declined")) actions.push("invite");
  if (pilot === "invited") actions.push("accept", "decline");
  if (pilot === "accepted") actions.push("activate", "decline");
  if (completed.has(status)) actions.push("payment");
  return actions;
}

function suggestedNext(lead) {
  if (typeof lead.suggestion === "string" && lead.suggestion) return lead.suggestion;
  if (scheduled.has(lead.status)) return "按约完成诊断，再回填实际交付。";
  if (completed.has(lead.status)) return "有意继续的经营者，可在本人确认后记录试用。";
  if (lead.status === "qualified") return "与客户确认沟通时段后记录预约。";
  if (lead.status === "needs_info") return "补足关键信息，再判断需求是否匹配。";
  if (lead.status === "closed") return "当前线索已结束。";
  return "核对需求与联系方式，确认下一步。";
}

const consultContext = { id: "", revision: 0, pending: null, ready: false };

function clearConsultContext() {
  consultContext.id = "";
  consultContext.revision++;
  consultContext.pending = null;
  consultContext.ready = false;
  const panel = byID("lead-detail");
  panel.removeAttribute("aria-busy");
  delete panel.dataset.leadContextId;
  panel.replaceChildren(el("h3", "进度与预约"), el("p", "选择客户后查看。", "hint"));
  const summary = byID("lead-appointment-summary");
  if (summary) summary.textContent = "";
}

function loadConsultContext(id, { force = false } = {}) {
  if (!id || state.view !== "leads" || state.leadID !== id) return;
  if (!force && consultContext.id === id) {
    if (consultContext.pending) return consultContext.pending;
    if (consultContext.ready) return;
  }
  const changedCustomer = consultContext.id !== id;
  consultContext.id = id;
  consultContext.ready = false;
  const revision = ++consultContext.revision;
  const panel = byID("lead-detail");
  panel.setAttribute("aria-busy", "true");
  if (changedCustomer || panel.childElementCount === 0) {
    delete panel.dataset.leadContextId;
    panel.replaceChildren(el("h3", "进度与预约"), el("p", "正在读取客户进度…", "hint"));
    const summary = byID("lead-appointment-summary");
    if (summary) summary.textContent = "";
  }
  const selected = () => state.view === "leads" && state.leadID === id && consultContext.revision === revision;
  consultContext.pending = request("/api/owner/leads/" + encodeURIComponent(id)).then((value) => {
    if (!selected()) return;
    renderLead(value.lead, value.events || []);
    consultContext.ready = true;
  }).catch((error) => {
    if (!selected()) return;
    const summary = byID("lead-appointment-summary");
    if (summary) summary.textContent = "";
    const message = el("p", error.message, "hint");
    message.setAttribute("role", "status");
    panel.replaceChildren(
      el("h3", "进度与预约"), message,
      button("重试", () => loadConsultContext(id, { force: true }))
    );
  }).finally(() => {
    if (consultContext.revision !== revision) return;
    consultContext.pending = null;
    panel.removeAttribute("aria-busy");
  });
  return consultContext.pending;
}

function renderLead(lead, events) {
  const panel = byID("lead-detail");
  const sameCustomer = panel.dataset.leadContextId === lead.id;
  const linked = events.filter((event) => event.action === "link_channel").at(-1);
  const currentChannel = lead.current_source || lead.current_channel || linked?.payload?.source;
  const header = el("header", "", "consult-detail-head");
  header.append(el("h3", "进度与预约"));
  const stage = el("span", statusNames[lead.status] || "未记录", "badge consult-context-stage");
  stage.dataset.status = lead.status;
  header.append(stage);

  const appointment = el("section", "", "consult-booking");
  const at = lead.scheduled_at ? formatDate(lead.scheduled_at) : "";
  const isBooked = lead.appointment_status === "scheduled" && Boolean(at);
  const previous = { cancelled: "预约已取消", completed: "原预约" }[lead.appointment_status];
  appointment.append(el("h4", isBooked ? "已确认的预约" : previous || "预约"));
  if (isBooked || (previous && at)) {
    const time = el("time", at);
    time.dateTime = lead.scheduled_at;
    appointment.append(time, el("small", "北京时间"));
  } else if (!previous) {
    appointment.append(el("p", "还没有确认预约。", "hint"));
  }
  if (lead.owner) appointment.append(el("p", "负责人 · " + lead.owner, "hint preserve"));
  const mobileSummary = byID("lead-appointment-summary");
  if (mobileSummary) mobileSummary.textContent = isBooked ? "预约 " + at + "（北京时间）" : "";

  const demand = block("客户需求", [
    el("p", lead.scenario || "暂无记录。", "consult-demand preserve"), summarize("目标", lead.goal), summarize("期望时间", lead.preferred_time)
  ]);
  const paid = lead.amount_minor > 0 ? currency.format(lead.amount_minor / 100) : "";
  const moreDetails = el("details", "", "consult-detail-disclosure");
  moreDetails.append(el("summary", "更多客户信息"), el("div", "", "consult-more-fields"));
  moreDetails.lastChild.append(...[
    summarize("咨询来源", sourceNames[lead.source] || lead.source || "未知"),
    summarize("当前承接渠道", currentChannel && (sourceNames[currentChannel] || currentChannel)),
    summarize("来源记录", evidenceNames[lead.source_evidence] || "未知"),
    summarize("来源凭据", lead.origin_ref), summarize("服务版本", lead.service_version),
    summarize("内容编号", lead.content_id), summarize("内容关联依据", lead.content_id && (contentEvidenceNames[lead.content_evidence] || "依据不明")),
    summarize("试用", pilotNames[lead.pilot_status || "none"] || lead.pilot_status), summarize("已登记实收", paid)
  ].filter(Boolean));

  const next = el("section", "", "consult-next");
  next.append(el("h4", "下一步"), el("p", suggestedNext(lead), "preserve"));
  const allowedActions = lead.allowed_actions;
  const validActions = (Array.isArray(allowedActions) ? allowedActions : availableActions(lead)).filter((action) => Object.hasOwn(eventNames, action));
  const preferred = { new: "qualify", needs_info: "qualify", qualified: "schedule", cancelled: "schedule", handoff: "resume", scheduled: "complete" }[lead.status];
  const bookingActions = el("div", "", "actions");
  const alternate = el("details", "", "consult-action-more");
  const actions = el("div", "", "actions");
  for (const action of validActions) {
    const name = action === "schedule" && scheduled.has(lead.status) ? "记录改约"
      : action === "handoff" ? "标记咨询待人工" : eventNames[action];
    const primary = action === preferred;
    const control = button(name, () => openAction(lead, action, name), primary ? "primary" : "secondary");
    if (primary) next.append(control);
    else if (isBooked && action === "schedule") bookingActions.append(control);
    else actions.append(control);
  }
  if (bookingActions.childElementCount) appointment.append(bookingActions);
  if (actions.children.length) alternate.append(el("summary", "更多处理操作"), actions);
  const history = el("ol", "", "timeline");
  for (const event of events) {
    const item = el("li");
    item.append(el("strong", eventNames[event.action] || event.action || "更新"), el("small", formatDate(event.created_at)));
    if (event.note) item.append(el("p", event.note, "preserve"));
    if (event.action === "link_channel" && event.payload?.source) {
      const source = event.payload.source;
      item.append(el("p", "承接渠道 " + (sourceNames[source] || source), "hint"));
    }
    if (event.action === "attribute_content" && event.payload && Object.hasOwn(event.payload, "content_id")) {
      const contentID = event.payload.content_id;
      const previousID = event.payload.previous_content_id;
      if (previousID && previousID !== contentID) {
        item.append(el("p", "原关联编号 " + previousID, "hint preserve"));
      }
      item.append(el("p", contentID ? "内容编号 " + contentID : "已清除内容关联", "hint preserve"));
    }
    history.append(item);
  }
  let followup = sameCustomer ? panel.querySelector(".consult-followup") : null;
  if (!followup) {
    followup = el("details", "", "consult-detail-disclosure consult-followup");
    followup.append(el("summary", "添加跟进记录"), followupEventForm(lead));
  }
  const followupFocus = followup.contains(document.activeElement) ? document.activeElement : null;
  const records = el("details", "", "consult-detail-disclosure");
  records.append(el("summary", "处理记录"), history.children.length ? history : el("p", "暂无记录。", "hint"));
  panel.dataset.leadContextId = lead.id;
  panel.replaceChildren(header, appointment, next);
  if (alternate.childElementCount) panel.append(alternate);
  panel.append(demand, records, followup, moreDetails);
  followupFocus?.focus({ preventScroll: true });
}

function openDialog(id) {
  const dialog = byID(id);
  const message = dialog.querySelector(".notice");
  if (message) setNotice(message);
  dialog.showModal();
}

function openAction(lead, action, name) {
  actionTarget = { id: lead.id, action };
  byID("action-heading").textContent = name;
  const form = byID("action-form");
  const fields = byID("action-fields");
  fields.replaceChildren();
  bodyKeys.delete(form);
  if (action === "schedule") {
    const time = field("scheduled_at", "datetime-local", true);
    time.value = localTimeValue(lead.scheduled_at);
    fields.append(label("已与客户确认的时段（北京时间）", time));
  }
  if (action === "assign") {
    const owner = field("owner", "text", true, 100);
    owner.value = lead.owner || "";
    fields.append(label("负责人", owner));
  }
  if (action === "payment") {
    const amount = field("amount_minor", "number", true);
    amount.min = "1";
    amount.step = "1";
    fields.append(label("实收金额（分）", amount));
  }
  if (action === "link_channel") {
    const select = el("select");
    select.name = "source";
    select.required = true;
    options(select, sourceNames, ["wechat", "qq", "douyin", "xiaohongshu", "wechat_video", "web", "other"]);
    fields.append(label("客户同意接续的渠道", select), label("原会话编号（选填）", field("origin_ref", "text", false, 600)));
  }
  if (action === "attribute_content") {
    const input = field("content_id", "text", !lead.content_id, 120);
    input.value = lead.content_id || "";
    const hint = lead.content_id ? "可在内容工作台复制新的已发布编号。留空会清除当前关联。" : "可在内容工作台复制编号。请先核对该作品与这条咨询的关联。";
    fields.append(label("已发布内容编号", input), el("p", hint, "hint"));
  }
  const mandatory = new Set(["complete", "activate", "invite", "payment", "link_channel", "attribute_content"]);
  const noteLabels = {
    complete: "交付记录", activate: "首条真实咨询的处理凭据", invite: "邀请记录", payment: "实收凭据",
    link_channel: "客户选择该渠道的凭据", attribute_content: "关联凭据"
  };
  fields.append(label(noteLabels[action] || "备注（选填）", field("note", "textarea", mandatory.has(action), 1500)));
  openDialog("action-dialog");
}

function serviceFields(form, data) {
  for (const name of ["title", "summary", "audience", "deliverable", "price", "duration"]) {
    form.elements[name].value = data?.[name] ?? "";
  }
}

async function loadService() {
  const [result, versions] = await Promise.all([
    request("/api/owner/service"),
    request("/api/owner/service/versions").catch(() => null)
  ]);
  if (state.view !== "service") return;
  serviceFields(byID("service-form"), result.draft || result.published);
  byID("service-config-draft").hidden = !Object.keys(setupData.config_draft || {}).some((key) => Object.hasOwn(configFieldNames, key));
  const panel = byID("service-public");
  panel.replaceChildren(el("h2", "当前公开版本"));
  const published = result.published;
  byID("unpublish-service").disabled = !published;
  serviceDraftExists = Boolean(result.draft);
  byID("publish-service").disabled = !serviceDraftExists;
  if (published) {
    panel.append(el("h3", published.title), el("p", published.summary, "preserve"));
    const facts = [
      summarize("适合谁", published.audience), summarize("交付内容", published.deliverable),
      summarize("费用", published.price), summarize("时长", published.duration && published.duration + " 分钟"),
      summarize("版本", published.version),
      summarize("更新", published.updated_at && formatDate(published.updated_at))
    ];
    panel.append(...facts.filter(Boolean));
  } else {
    panel.append(el("p", "服务尚未发布。保存并发布草稿后，客户才能提交咨询。", "empty"));
  }
  if (Array.isArray(versions) && versions.length) {
    const history = el("div", "", "info-block");
    history.append(el("h3", "发布历史"));
    for (const version of versions) {
      const entry = el("details");
      entry.append(
        el("summary", "版本 " + version.version + " · " + formatDate(version.updated_at)),
        el("p", version.title, "preserve"),
        el("p", version.summary, "preserve"),
        el("p", version.price + " · " + version.duration + " 分钟", "hint")
      );
      history.append(entry);
    }
    panel.append(history);
  }
}

async function changeService(action) {
  const control = byID(action + "-service");
  if (control.disabled) return;
  control.disabled = true;
  try {
    await request("/api/owner/service/" + action, "POST", {});
    await loadService();
    notify(action === "publish" ? "服务已发布。" : "服务已撤回。");
  } catch (error) {
    control.disabled = false;
    notify(error.message, true);
  }
}

function channelName(channel) {
  return sourceNames[channel] || channel;
}

function externalURL(value) {
  try {
    const url = new URL(value);
    return ["https:", "http:"].includes(url.protocol) ? url.href : "";
  } catch {
    return "";
  }
}

function contentItems(value) {
  if (value == null || value === "") return [];
  const values = Array.isArray(value) ? value : [value];
  return values.map((item) => {
    if (typeof item === "object" && item !== null) return Object.values(item).filter(Boolean).join(" · ");
    return String(item);
  });
}

function contentSection(title, items) {
  if (!items.length) return null;
  const list = el("ul");
  for (const item of items) list.append(el("li", item, "preserve"));
  return block(title, [list]);
}

async function loadContent(id = state.contentID) {
  const result = await request("/api/owner/content");
  state.content = Array.isArray(result) ? result : (result?.content || []);
  if (state.view !== "content") return;
  selectContent(state.content.some((item) => item.id === id) ? id : state.content[0]?.id);
  if (byID("content-plan-panel").open) await loadContentPlans();
  if (byID("content-queue-panel").open) await loadContentQueue();
}

const planStateLabels = {
  disabled: "已停用", waiting: "等待下次生成", due: "已到生成时间",
  waiting_for_review: "已有待审稿", waiting_for_schedule: "等待安排发布时间"
};
const queueStateLabels = { scheduled: "已排期", due: "到发布时间", overdue: "已逾期", failed: "发布失败" };

async function loadContentPlans() {
  const plans = await request("/api/owner/content/plans");
  if (state.view !== "content" || !byID("content-plan-panel").open) return;
  contentPlans = plans;
  renderContentPlan();
}

function renderContentPlan() {
  const form = byID("content-plan-form");
  const channel = form.elements.channel.value;
  const plan = contentPlans.find((value) => value.channel === channel);
  const templates = state.content.filter((item) => item.channel === channel);
  const select = form.elements.template_id;
  select.replaceChildren(el("option", "请选择参考内容"));
  select.options[0].value = "";
  for (const item of templates) {
    const option = el("option", item.title);
    option.value = item.id;
    select.append(option);
  }
  if (plan?.template_id && !templates.some((item) => item.id === plan.template_id)) {
    const preserved = el("option", "当前参考内容");
    preserved.value = plan.template_id;
    select.append(preserved);
  }
  select.value = plan?.template_id || "";
  form.elements.enabled.checked = Boolean(plan?.enabled);
  form.elements.interval_days.value = plan?.interval_days || 7;
  form.elements.next_run_at.value = localTimeValue(plan?.next_run_at || new Date());
  byID("content-plan-summary").textContent = planStateLabels[plan?.state || "disabled"];
  syncContentPlan();
}

function syncContentPlan() {
  const form = byID("content-plan-form");
  for (const field of [form.elements.template_id, form.elements.next_run_at, form.elements.interval_days]) {
    field.required = form.elements.enabled.checked;
    field.disabled = !form.elements.enabled.checked;
  }
}

async function loadContentQueue() {
  const entries = await request("/api/owner/content/queue");
  if (state.view !== "content" || !byID("content-queue-panel").open) return;
  const container = byID("content-queue");
  container.replaceChildren(...entries.map((entry) => block(entry.title, [
    summarize("状态", queueStateLabels[entry.state] || entry.state),
    summarize("渠道", channelName(entry.channel)),
    summarize("计划时间", entry.scheduled_at && formatDate(entry.scheduled_at)),
    summarize("原因", entry.publication_failure),
    button("打开稿件", async () => {
      try {
        const item = await request("/api/owner/content/" + encodeURIComponent(entry.id));
        if (state.view !== "content") return;
        if (!state.content.some((value) => value.id === item.id)) state.content.push(item);
        selectContent(item.id);
      } catch (error) {
        notify(error.message, true);
      }
    })
  ])));
  if (!entries.length) container.append(el("p", "没有待发布或异常稿件。", "hint"));
}

async function loadContentAnalyses() {
  const analyses = await request("/api/owner/content/analyses");
  if (state.view !== "content" || !byID("content-analysis-panel").open) return;
  const container = byID("content-analysis-list");
  container.replaceChildren(...analyses.map((item) => {
    const hypotheses = el("ul", "", "review-list");
    for (const value of item.hypotheses || []) {
      hypotheses.append(el("li", [value.idea, value.metric, value.comparison].filter(Boolean).join(" · "), "preserve"));
    }
    return block(item.title, [
      summarize("来源", item.source_url),
      item.video && summarize("视频规格", item.video.width + "×" + item.video.height + " · " + item.video.duration_seconds + " 秒"),
      contentSection("观察", item.observations || []),
      hypotheses.children.length ? block("选题假设", [hypotheses]) : null,
      button("用这条分析生成草稿", () => openContentDraft(item))
    ]);
  }));
  if (!analyses.length) container.append(el("p", "还没有参考内容分析。", "hint"));
}

function openContentDraft(analysis) {
  contentAnalysisID = analysis?.id || "";
  const source = byID("content-analysis-source");
  source.hidden = !analysis;
  source.textContent = analysis ? "参考分析 " + analysis.title : "";
  if (analysis) {
    const topic = byID("content-form").elements.topic;
    if (!topic.value) topic.value = (analysis.hypotheses[0]?.idea || "").slice(0, 300);
  }
  openDialog("content-dialog");
}

function addScheduleControls(holder, item) {
  const form = el("form");
  const date = field("scheduled_at", "datetime-local", true);
  date.value = localTimeValue(item.scheduled_at);
  const submit = el("button", item.scheduled_at ? "更新排期" : "安排发布时间", "secondary");
  submit.type = "submit";
  form.append(label("发布时间（北京时间）", date), submit);
  bindForm(form, (_, data) => contentAction(item.id, {
    action: "schedule", scheduled_at: new Date(data.scheduled_at + "+08:00").toISOString()
  }, "已保存发布排期。"));
  const controls = [form];
  if (item.scheduled_at) {
    controls.push(button("取消排期", () =>
      contentAction(item.id, { action: "unschedule" }, "已取消排期。").catch((error) => notify(error.message, true))));
    const issue = el("form");
    const record = el("button", "登记发布失败", "secondary");
    record.type = "submit";
    issue.append(label("实际失败原因", field("failure", "textarea", true, 350)), record);
    bindForm(issue, (_, data) => contentAction(item.id, { action: "publication_failed", failure: data.failure }, "已登记发布失败。"));
    controls.push(issue);
  }
  holder.append(block("发布排期", [
    summarize("当前排期", item.scheduled_at && formatDate(item.scheduled_at)),
    summarize("失败原因", item.publication_failure),
    ...controls
  ]));
}

function selectContent(id) {
  state.contentID = id;
  const list = byID("content-list");
  if (!state.content.length) {
    list.replaceChildren(el("p", "还没有内容。写下一个真实场景，生成供审核的草稿。", "empty"));
    byID("content-detail").replaceChildren(el("p", "选择一条内容查看详情。", "empty"));
    return;
  }
  list.replaceChildren(...state.content.map((item) => {
    const line = button(item.title, () => selectContent(item.id), "content-row");
    if (item.id === id) line.setAttribute("aria-current", "true");
    line.append(badge(contentNames[item.status] || item.status));
    return line;
  }));
  const current = state.content.find((item) => item.id === id);
  if (current) renderContent(current);
}

function copyableReference(name, value, copyLabel) {
  const input = field("content-reference", "text");
  input.value = value;
  input.readOnly = true;
  const copy = button(copyLabel, async () => {
    try {
      await navigator.clipboard.writeText(value);
      notify(name + "已复制。");
    } catch {
      input.focus();
      input.select();
      notify("已选中" + name + "，可手动复制。");
    }
  });
  const reference = el("div", "", "content-reference");
  reference.append(label(name, input), copy);
  return reference;
}

function renderContent(item) {
  const holder = el("div", "", "content-details");
  const metadata = el("p", [channelName(item.channel), contentNames[item.status] || item.status].join(" · "), "hint");
  holder.append(el("h2", item.title), metadata, copyableReference("内容编号", item.id, "复制内容编号"));
  const profile = [
    summarize("选题", item.topic), summarize("经营者画像", item.audience), summarize("客户画像", item.customer_profile),
    summarize("场景", item.scene), summarize("行为假设", item.hypothesis), summarize("公开依据", item.proof)
  ];
  holder.append(block("选题与用户", profile));
  const copy = field("copy", "textarea", true);
  copy.rows = 6;
  copy.value = item.copy || "";
  copy.readOnly = item.status !== "draft";
  holder.append(block("文案", [label("可审核文案", copy)]));
  const sections = [
    contentSection("视频分镜", contentItems(item.shots)),
    contentSection("生图描述", contentItems(item.image_brief)),
    contentSection("审阅检查", contentItems(item.quality_checks))
  ];
  holder.append(...sections.filter(Boolean));
  const prefix = "/api/owner/content/" + encodeURIComponent(item.id);
  const downloads = el("div", "", "actions");
  const media = [["下载封面 PNG", "cover"]];
  if (item.format !== "graphic") media.push(["下载分镜视频 MP4", "video"]);
  for (const [name, route] of media) {
    const link = el("a", name, "secondary button-link");
    link.href = prefix + "/media/" + route;
    link.download = "";
    downloads.append(link);
  }
  holder.append(downloads, el("p", item.format === "graphic" ?
    "发布前请检查配图、字号和文案依据。" :
    "视频为本地渲染的无声分镜稿。发布前请检查素材、字号、事实与咨询入口。", "hint"));
  if (item.status === "draft") {
    const approval = button("批准文案", async () => {
      if (!copy.reportValidity() || approval.disabled) return;
      approval.disabled = true;
      try {
        await contentAction(item.id, { action: "approve", copy: copy.value }, "内容已批准。");
      } catch (error) {
        notify(error.message, true);
      } finally {
        approval.disabled = false;
      }
    }, "primary");
    holder.append(approval);
  }
  if (item.status === "approved") {
    addScheduleControls(holder, item);
    const publish = el("form");
    publish.append(label("已发布链接", field("link", "url", true, 1000)), el("p", "请先在对应平台人工发布，再登记实际链接。", "hint"));
    const submit = el("button", "登记发布", "primary");
    submit.type = "submit";
    publish.append(submit);
    bindForm(publish, (_, data) => contentAction(item.id, { action: "publish", link: data.link }, "已登记发布链接。"));
    holder.append(publish);
  }
  const impact = item.status === "published" ? el("div", "", "content-impact") : null;
  if (impact) {
    const inquiryURL = new URL("/", location.origin);
    inquiryURL.search = new URLSearchParams({ source: item.channel, content_id: item.id });
    holder.append(block("咨询入口", [
      copyableReference("咨询链接", inquiryURL.href, "复制咨询链接"),
      el("p", "可用于允许外链的渠道。链接带来的关联记为来访者提供，平台来源仍待核验。", "hint")
    ]));
    appendMetrics(holder, item);
    holder.append(block("线索结果", [el("p", "按当前内容关联统计正式线索，每条线索只计一次。", "hint"), impact]));
  }
  byID("content-detail").replaceChildren(holder);
  if (impact) loadContentImpact(item.id, impact);
}

async function loadContentImpact(id, target) {
  const status = el("p", "正在读取线索结果。", "hint");
  status.setAttribute("role", "status");
  target.replaceChildren(status);
  const selected = () => state.view === "content" && state.contentID === id && target.isConnected;
  try {
    const impact = await request("/api/owner/content/" + encodeURIComponent(id) + "/impact");
    if (!selected()) return;
    const table = el("table", "", "content-impact-table");
    table.setAttribute("aria-label", "按依据统计的线索结果");
    const header = el("tr");
    for (const name of ["关联依据", "咨询", "有效", "预约", "交付"]) {
      const column = el("th", name);
      column.scope = "col";
      header.append(column);
    }
    const thead = el("thead");
    thead.append(header);
    const body = el("tbody");
    const evidence = [
      ["operator_recorded", contentEvidenceNames.operator_recorded],
      ["visitor_provided", contentEvidenceNames.visitor_provided],
      ["unknown", contentEvidenceNames.unknown]
    ];
    for (const [key, title] of evidence) {
      const row = el("tr");
      const heading = el("th", title);
      heading.scope = "row";
      row.append(heading);
      for (const metric of ["inquiries", "qualified", "booked", "completed"]) {
        const count = impact[key]?.[metric];
        row.append(el("td", Number.isFinite(count) ? count : "—"));
      }
      body.append(row);
    }
    table.append(thead, body);
    const wrapper = el("div", "", "table-scroll");
    wrapper.append(table);
    target.replaceChildren(wrapper);
  } catch (error) {
    if (!selected()) return;
    status.textContent = error.message;
    const retry = button("重新读取", () => loadContentImpact(id, target));
    target.replaceChildren(status, retry);
  }
}

function appendMetrics(holder, item) {
  const url = externalURL(item.link);
  if (url) {
    const link = el("a", "查看已登记内容");
    link.href = url;
    link.target = "_blank";
    link.rel = "noopener noreferrer";
    holder.append(link);
  }
  const form = el("form");
  const grid = el("div", "", "form-grid content-counts");
  const metrics = [["views", "浏览"], ["inquiries", "咨询"], ["qualified", "有效咨询"]];
  for (const [key, text] of metrics) {
    const input = field(key, "number", true);
    input.min = 0;
    input.step = 1;
    input.value = item[key] ?? 0;
    grid.append(label(text, input));
  }
  const submit = el("button", "回填观察数据", "primary");
  submit.type = "submit";
  form.append(el("h3", "平台数据（人工回填）"), grid, submit);
  if (item.measured_at) form.append(el("p", "上次记录 " + formatDate(item.measured_at), "hint"));
  bindForm(form, (_, values) => contentAction(
    item.id,
    { action: "measure", views: Number(values.views), inquiries: Number(values.inquiries), qualified: Number(values.qualified) },
    "已保存本次观察。"
  ));
  holder.append(form);
}

async function contentAction(id, data, message) {
  await request("/api/owner/content/" + encodeURIComponent(id) + "/actions", "POST", data);
  await loadContent(id);
  notify(message);
}

const leadSources = ["unknown", "web", "douyin", "xiaohongshu", "wechat", "wechat_video", "qq", "referral", "ai", "search", "manual", "invite", "content", "other"];
options(byID("lead-source"), sourceNames, leadSources);

for (const nav of document.querySelectorAll("button[data-view]")) {
  nav.addEventListener("click", () => {
    if (nav.dataset.view === "content") window.hideGraphicStudio?.();
    switchView(nav.dataset.view);
  });
}
for (const close of document.querySelectorAll("button[data-close]")) {
  close.addEventListener("click", () => close.closest("dialog").close());
}

bindForm(byID("login-form"), async (form, data) => {
  await request("/api/login", "POST", data);
  form.reset();
  await enterAfterLogin();
});
byID("retry-setup").addEventListener("click", enterAfterLogin);
async function exit() {
  try {
    await request("/api/logout", "POST", {});
    loginScreen();
  } catch (error) {
    if (!setup.hidden) setNotice(byID("setup-notice"), error.message, true);
    else notify(error.message, true);
  }
}
byID("logout").addEventListener("click", exit);
byID("setup-logout").addEventListener("click", exit);

byID("open-setup").addEventListener("click", async () => {
  try {
    setupData = await request("/api/owner/setup");
    showSetup(setupData.stage === "setup" ? 2 : 1);
  } catch (error) {
    notify(error.message, true);
  }
});
byID("setup-open-existing").addEventListener("click", () => openWorkbench());
byID("setup-back").addEventListener("click", () => showSetup(1));
byID("setup-finish").addEventListener("click", finishSetup);
byID("setup-skip").addEventListener("click", finishSetup);

bindForm(byID("setup-identity-form"), async (form, values) => {
  const input = { identity_kind: values.identity_kind, display_name: values.display_name,
    business: setupBusinessValue(form, values.business_scene, values.business_note) };
  const saved = await request("/api/owner/setup/identity", "PUT", input);
  setupData = { ...setupData, ...saved, identity: saved?.identity ?? input };
  showSetup(2);
});
byID("setup-trial-sample").addEventListener("change", applySetupTrialSample);
byID("setup-trial-form").addEventListener("change", (event) => {
  if (event.target.name === "question_mode") applySetupTrialSample();
});
byID("setup-trial-form").addEventListener("invalid", (event) => {
  if (event.target.name === "business_notes") byID("setup-trial-edit").open = true;
}, true);
byID("setup-trial-form").addEventListener("input", (event) => {
  if (event.target.name === "task") setupCustomQuestion = event.target.value;
});
bindForm(byID("setup-trial-form"), async (form, values) => {
  clearTrial();
  const input = { task: values.task, business_notes: values.business_notes, use_model: form.elements.use_model.checked };
  const result = await request("/api/owner/setup/trial", "POST", input);
  if (state.view === "setup" && !byID("setup-step-two").hidden &&
      form.elements.task.value === input.task && form.elements.business_notes.value === input.business_notes &&
      form.elements.use_model.checked === input.use_model) {
    showTrial(result, input);
  }
});
bindForm(byID("knowledge-form"), async (form) => {
  setNotice(byID("knowledge-status"));
  const result = await request("/api/owner/knowledge/upload", "POST", new FormData(form));
  form.reset();
  await loadKnowledge(result.id);
  setNotice(byID("knowledge-status"), "资料已上传，可核对解析结果。");
});
bindForm(byID("knowledge-search-form"), async (form, data) => {
  const result = await request("/api/owner/knowledge/search", "POST", {
    question: data.question, semantic: form.elements.semantic.checked
  });
  if (state.view !== "knowledge") return;
  const container = byID("knowledge-search-result");
  container.replaceChildren(el("p", result.message, "hint"));
  if (result.fact) {
    const fact = result.fact;
    container.append(block(fact.title, [
      el("p", fact.text, "preserve"),
      summarize("出处", [fact.filename, "版本 " + fact.version, knowledgeLocation(fact)].filter(Boolean).join(" · "))
    ]));
  }
});

let originalConsultation = null;

function openLeadForm(original = null, newMessage = "") {
  const form = byID("lead-form");
  const fields = form.elements;
  const context = byID("lead-original-consultation");
  const repeating = Boolean(original);
  if (repeating || originalConsultation) {
    form.reset();
    bodyKeys.delete(form);
  }
  originalConsultation = original;
  fields.contact.readOnly = repeating;
  fields.source.disabled = repeating;
  fields.is_test.disabled = repeating;
  byID("lead-origin-ref").hidden = repeating;
  byID("new-lead-heading").textContent = repeating ? "新建复约咨询" : "录入客户咨询";
  context.hidden = !repeating;
  if (repeating) {
    fields.contact.value = original.contact;
    fields.source.value = original.source;
    fields.is_test.checked = original.is_test;
    fields.scenario.value = newMessage;
    context.textContent = original.contact + " · " + (sourceNames[original.source] || original.source) + " · 原咨询 #" + original.id.slice(-6);
    context.title = "原咨询 #" + original.id;
  }
  openDialog("lead-dialog");
  if (repeating) fields.scenario.focus();
}

byID("open-lead-form").addEventListener("click", () => openLeadForm());
async function refreshLeadSummary() {
  const result = await request("/api/owner/leads/summary");
  if (state.view === "leads" && byID("customer-operations").open) renderSummary(result);
}

byID("customer-operations").addEventListener("toggle", () => {
  if (state.view === "leads" && byID("customer-operations").open) {
    refreshLeadSummary().catch((error) => notify(error.message, true));
  }
});
bindForm(byID("progress-form"), async (_, data) => {
  const input = { question: data.question };
  if (state.leadID) input.lead_id = state.leadID;
  const result = await request("/api/owner/progress", "POST", input);
  const form = byID("progress-form");
  if (!workspace.hidden && state.view === "leads" && form.elements.question.value === input.question &&
      (result.query !== "lead_progress" || (state.leadID || undefined) === input.lead_id)) {
    renderProgress(result);
  }
});
for (const example of document.querySelectorAll("[data-progress-example]")) {
  example.addEventListener("click", () => {
    const form = byID("progress-form");
    form.elements.question.value = example.dataset.progressExample;
    form.requestSubmit();
  });
}
byID("followup-panel").addEventListener("toggle", () => {
  if (!byID("followup-panel").open) return;
  loadFollowups();
  request("/api/owner/followups/schedule").then((schedule) => {
    if (!workspace.hidden && byID("followup-panel").open) renderFollowupSchedule(schedule);
  }).catch((error) => notify(error.message, true));
});
bindForm(byID("followup-schedule-form"), async (form, data) => {
  const schedule = await request("/api/owner/followups/schedule", "PUT", {
    enabled: form.elements.enabled.checked, local_time: data.local_time
  });
  if (!workspace.hidden) renderFollowupSchedule(schedule);
});
byID("scan-followups").addEventListener("click", async (event) => {
  const control = event.currentTarget;
  control.disabled = true;
  try {
    await loadFollowups(true);
  } finally {
    control.disabled = false;
  }
});
bindForm(byID("lead-form"), async (form, data) => {
  const original = originalConsultation;
  if (original) {
    data.source = original.source;
    data.origin_ref = "原咨询 #" + original.id;
  }
  data.is_test = original ? original.is_test : form.elements.is_test.checked;
  const lead = await request("/api/owner/leads", "POST", requestBody(form, data));
  form.reset();
  byID("lead-dialog").close();
  window.CustomerInbox?.refresh();
  await openFollowupLead(lead.id);
  notify(original ? "复约咨询已保存。" : "客户咨询已保存。");
});
bindForm(byID("action-form"), async (form, values) => {
  const target = actionTarget;
  const data = { ...values, action: target.action };
  if (data.scheduled_at) data.scheduled_at = new Date(data.scheduled_at + "+08:00").toISOString();
  if (data.amount_minor) data.amount_minor = Number(data.amount_minor);
  await request("/api/owner/leads/" + encodeURIComponent(target.id) + "/actions", "POST", requestBody(form, data));
  byID("action-dialog").close();
  await window.CustomerInbox?.refreshConversation(target.id);
  if (byID("customer-operations").open) await refreshLeadSummary();
  notify("客户进度已更新。");
});

bindForm(byID("service-form"), async (_, data) => {
  data.duration = Number(data.duration);
  await request("/api/owner/service", "PUT", data);
  await loadService();
  notify("草稿已保存。");
});
byID("copy-config-draft").addEventListener("click", () => {
  const form = byID("service-form");
  for (const [key, value] of Object.entries(setupData.config_draft || {})) {
    if (Object.hasOwn(configFieldNames, key)) form.elements[key].value = value;
  }
  byID("publish-service").disabled = true;
  notify("已载入确认字段。请核对后保存服务草稿。");
});
byID("service-form").addEventListener("input", () => {
  if (serviceDraftExists) {
    byID("publish-service").disabled = true;
    notify("草稿有未保存的修改。保存后可发布。");
  }
});
byID("publish-service").addEventListener("click", () => changeService("publish"));
byID("unpublish-service").addEventListener("click", () => changeService("unpublish"));

byID("open-content-form").addEventListener("click", () => openContentDraft());
byID("content-analysis-panel").addEventListener("toggle", () => {
  if (byID("content-analysis-panel").open) loadContentAnalyses().catch((error) => notify(error.message, true));
});
bindForm(byID("content-analysis-form"), async (form) => {
  const data = new FormData(form);
  if (!data.get("video")?.size) data.delete("video");
  await request("/api/owner/content/analyses", "POST", data);
  form.reset();
  await loadContentAnalyses();
  notify("分析已保存。");
});
byID("content-plan-panel").addEventListener("toggle", () => {
  if (byID("content-plan-panel").open) loadContentPlans().catch((error) => notify(error.message, true));
});
byID("content-queue-panel").addEventListener("toggle", () => {
  if (byID("content-queue-panel").open) loadContentQueue().catch((error) => notify(error.message, true));
});
byID("content-plan-form").elements.channel.addEventListener("change", renderContentPlan);
byID("content-plan-form").elements.enabled.addEventListener("change", syncContentPlan);
bindForm(byID("content-plan-form"), async (form, data) => {
  const plan = { enabled: form.elements.enabled.checked };
  if (plan.enabled) {
    plan.template_id = data.template_id;
    plan.interval_days = Number(data.interval_days);
    plan.next_run_at = new Date(data.next_run_at + "+08:00").toISOString();
  }
  await request("/api/owner/content/plans/" + encodeURIComponent(data.channel), "PUT", plan);
  await loadContentPlans();
  notify("内容计划已保存。");
});
byID("run-content-plans").addEventListener("click", async (event) => {
  const control = event.currentTarget;
  control.disabled = true;
  try {
    const drafts = await request("/api/owner/content/plans/run", "POST", {});
    await loadContent(drafts[0]?.id);
    notify(drafts.length ? "新草稿已生成，等待审核。" : "当前没有需要生成的计划。");
  } catch (error) {
    notify(error.message, true);
  } finally {
    control.disabled = false;
  }
});
bindForm(byID("content-form"), async (form, data) => {
  const source = contentAnalysisID ? "/analyses/" + encodeURIComponent(contentAnalysisID) + "/draft" : "";
  const record = await request("/api/owner/content" + source, "POST", data);
  form.reset();
  byID("content-dialog").close();
  await loadContent(record.id);
  notify("草稿已生成，可以开始审核。");
});

request("/api/session").then(enterAfterLogin).catch((error) => {
  if (error.status !== 401) {
    setNotice(byID("login-error"), "暂时无法读取登录状态，请使用口令登录。", true);
  }
});
