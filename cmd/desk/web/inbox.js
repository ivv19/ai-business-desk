"use strict";

(() => {
  const base = "/api/owner/inbox";
  const interval = 4000;
  const limit = 16;
  const maxWindows = 3;
  const pinKey = "desk-inbox-pins";
  const narrow = matchMedia("(max-width: 820px)");
  const dialog = byID("inbox-conversation");
  const chat = byID("inbox-dialog-messages");
  const resetReplyUsage = setupReplyUsage();
  const resetSimulation = setupSimulation();
  const search = byID("inbox-search");
  const reasons = {
    new_message: ["客户新消息", "attention"],
    queued: ["助手正在准备", "waiting"],
    processing: ["助手正在准备", "waiting"],
    pending_review: ["助手已拟稿", "review"],
    approved_unsent: ["已批准 · 未发出", "attention"],
    handoff: ["需要你接手", "attention"],
    operator_sent: ["已记录发出", "handled"],
    agent_sent: ["助手已发送", "handled"],
    wechat_accepted: ["微信客服已受理", "handled"],
    wechat_failed: ["微信发送失败", "attention"],
    wechat_uncertain: ["待核实发送结果", "attention"],
    wechat_cancelled: ["微信回复未提交", "attention"],
    closed: ["已结束", "handled"],
    do_not_contact: ["已停止联系", "handled"],
    acknowledged: ["无需回复", "handled"],
    no_reply: ["无需回复", "handled"]
  };
  const priorityLabels = { urgent: "紧急", high: "优先", normal: "普通" };
  const priorityReasons = {
    customer_dispute: "客户提出退款、投诉等需要处理的事项",
    handoff: "等待人工接手",
    send_failed: "发送失败，等你处理",
    send_uncertain: "发送结果需要确认",
    send_cancelled: "回复未提交",
    approved_unsent: "回复已确认，尚未发出"
  };
  const businessStages = { needs_info: "待补充信息", qualified: "有效咨询", scheduled: "已预约", cancelled: "已取消预约", completed: "已交付" };
  const wechatStatuses = {
    queued: "等待发送", sending: "正在提交给微信客服", accepted: "微信客服已受理",
    failed: "微信发送失败", uncertain: "发送结果待核实", cancelled: "本次发送已取消"
  };
  const wechatReasons = {
    send_disabled: "当前账号只接收消息。",
    human_paused: "经营者正在接待。",
    conversation_closed: "会话已结束。",
    window_closed: "微信客服的回复时限已过。",
    newer_customer_message: "客户消息已更新，请先核对最新一条。"
  };
  const roles = { customer: "客户", agent: "助手", operator: "经营者", system: "系统" };
  const summary = new Map();
  const previews = new Map();
  const cards = new Map();
  const reads = new Map();
  const replyEdits = new Map();
  const replyByteLimit = 2048;
  const replyEncoder = new TextEncoder();
  let pinned = readPins();
  let focusIDs = [];
  let focusSelection = "";
  let rows = [];
  let cursor = "";
  let filter = "all";
  let version = "";
  let active = false;
  let generation = 0;
  let listRun = 0;
  let detailRun = 0;
  let tick;
  let queryTick;
  let pollingGeneration = -1;
  let openedID = "";
  let opened = null;
  let openedReview = null;
  let checkedRevision = "";
  let olderCursor = "";
  let olderMessages = [];
  const working = new Set();
  let selectionRun = 0;

  function showing() {
    return active && !dialog.hidden && (!narrow.matches || byID("consult-grid").dataset.panel === "detail");
  }

  function sameSelection(id, selection) {
    return showing() && openedID === id && selectionRun === selection;
  }
  let lastFocused = null;

  function readPins() {
    try {
      const values = JSON.parse(localStorage.getItem(pinKey) || "[]");
      return Array.isArray(values) ? [...new Set(values.filter((id) => typeof id === "string" && /^[a-z0-9-]{1,80}$/i.test(id)))].slice(0, maxWindows) : [];
    } catch {
      return [];
    }
  }

  function savePins() {
    try { localStorage.setItem(pinKey, JSON.stringify(pinned)); } catch {}
  }

  function control(text, callback, style = "secondary") {
    const node = el("button", text, style);
    node.type = "button";
    if (callback) node.addEventListener("click", callback);
    return node;
  }

  function reason(item) {
    if (item.owner_paused) return ["你正在接待", "attention"];
    return reasons[item.inbox_reason || item.reason] ||
      (item.queue === "attention" ? ["待处理", "attention"] : [item.queue === "handled" ? "已处理" : "", "handled"]);
  }

  function describe(item) {
    return {
      priority: priorityLabels[item.priority] || priorityLabels.normal,
      priorityReason: priorityReasons[item.priority_reason] || "",
      status: reason(item)[0]
    };
  }

  function badgeFor(item) {
    const [text, level] = reason(item);
    const node = el("span", text, "inbox-badge");
    node.dataset.level = level;
    return node;
  }

  function titleFor(item) {
    return item.contact || "未留称呼";
  }

  function sourceFor(item) {
    const source = item.wechat_channel ? "微信客服" : sourceNames[item.source] || "未标明渠道";
    return item.is_test ? source + " · 测试" : source;
  }

  function identityFor(item) {
    return [sourceFor(item), item.id && "#" + item.id.slice(-6)].filter(Boolean).join(" · ");
  }

  function priorityFor(item, explain = false) {
    const level = item.priority || "normal";
    const { priority, priorityReason } = describe(item);
    const wrapper = el("span", "", "inbox-priority");
    const label = el("span", priority, "inbox-priority-label");
    label.dataset.priority = level;
    if (priorityReason && !explain) label.title = priorityReason;
    wrapper.append(label);
    if (priorityReason && explain) wrapper.append(el("span", priorityReason, "inbox-priority-reason"));
    return wrapper;
  }

  function avatarFor(item) {
    const name = titleFor(item);
    const initial = Array.from(name)[0];
    const node = el("span", initial, "inbox-avatar");
    node.dataset.tone = String(initial.codePointAt(0) % 4);
    node.setAttribute("aria-hidden", "true");
    return node;
  }

  function updateStatus(state) {
    const indicator = byID("inbox-sync");
    indicator.dataset.state = state;
    indicator.textContent = { current: "自动更新", loading: "正在连接", retry: "连接中断，正在重试" }[state];
  }

  function shellNotice(message = "", isError = false) {
    setNotice(byID("inbox-list-error"), message, isError);
  }

  function dialogueNotice(message = "", isError = false) {
    setNotice(byID("inbox-dialog-notice"), message, isError);
  }

  function detailPath(id) {
    return base + "/" + encodeURIComponent(id);
  }

  function leadPath(id) {
    return "/api/owner/leads/" + encodeURIComponent(id);
  }

  function messageBubble(message, compact = false) {
    const isDraft = message.role === "agent" && !["sent", "sent_confirmed", "agent_sent"].includes(message.status);
    const text = String(message.text || "");
    const node = el("div", "", "inbox-message");
    node.dataset.role = message.role;
    node.dataset.draft = String(isDraft);
    const draftLabel = { approved: "助手草稿 · 已批准", handoff: "助手 · 转人工", no_reply: "助手 · 无需回复" }[message.status] || "助手草稿";
    const recorded = {
      sent_manually: "经营者 · 已记录发出", quote_recorded: "经营者 · 已记录报价", acknowledged: "客户 · 无需回复",
      wechat_accepted: "经营者 · 微信客服已受理", wechat_operator: "经营者 · 微信客服"
    };
    const roleLabel = isDraft ? draftLabel : recorded[message.status] || roles[message.role] || "记录";
    const labelText = compact ? roleLabel : [roleLabel, message.created_at && formatDate(message.created_at)].filter(Boolean).join(" · ");
    const snippet = compact && text.length > 125 ? text.slice(0, 125).trimEnd() + "…" : text;
    node.append(el("span", labelText, "inbox-message-label"), el("p", snippet, "inbox-bubble"));
    return node;
  }

  function modelLabel(intent, reply) {
    if (!intent) return "";
    if (intent.photo_tip && intent.photo_tip === reply) return "本机模型建议";
    if (intent.status === "used") {
      const terms = {camera_anxiety: "镜头紧张", photo_outcome: "效果顾虑", retouching: "修图偏好", product_photo: "商品卖点", raw_files: "原片"};
      const recognized = (intent.topics || []).map(t => terms[t]).filter(Boolean);
      return recognized.length ? "模型识别到" + recognized.join("、") : "模型已识别";
    }
    if (intent.status === "rule_only") return "本地处理";
    return intent.status === "disabled" ? "未配置模型，已用本地规则" : "模型未能识别，已用本地规则";
  }

  function setupSimulation() {
    const modal = byID("simulation-dialog");
    const form = byID("simulation-form");
    const input = byID("simulation-message");
    const useModel = byID("simulation-model");
    const sample = byID("simulation-sample");
    const log = byID("simulation-log");
    const reset = byID("simulation-reset");
    const submit = form.querySelector("button[type=submit]");
    const progress = byID("simulation-progress");
    const notice = byID("simulation-notice");
    const labels = {
      ready: "助手", need_info: "助手 · 继续了解", confirm_slot: "助手 · 待确认",
      handoff: "助手 · 需人工处理", no_reply: "助手 · 无需回复"
    };
    const maxTurns = 12;
    let messages = [];
    let pending = false;

    function update() {
      const done = messages.length >= maxTurns;
      const length = Array.from(input.value.trim()).length;
      const tooLong = length > 600;
      log.hidden = messages.length === 0;
      sample.hidden = !log.hidden || pending || length > 0;
      input.readOnly = pending;
      useModel.disabled = pending || done;
      input.hidden = submit.hidden = done;
      submit.disabled = pending || !length || tooLong;
      submit.textContent = pending ? "正在试回…" : messages.length ? "继续追问" : "看助手怎么回";
      progress.textContent = done ? "本次演练已满 12 轮，可以重新开始。" :
        (messages.length + " / " + maxTurns + " 轮 · " + length + " / 600 字");
      progress.classList.toggle("required", tooLong);
    }

    function clear() {
      messages = [];
      pending = false;
      log.replaceChildren();
      useModel.checked = false;
      setNotice(notice);
      input.value = "";
      update();
    }

    byID("open-simulation").addEventListener("click", () => {
      modal.showModal();
      log.scrollTop = log.scrollHeight;
      if (!input.hidden) input.focus();
    });
    reset.addEventListener("click", () => {
      clear();
      input.focus();
    });
    sample.querySelector("button").addEventListener("click", () => {
      input.value = sample.querySelector("p").textContent;
      update();
      input.focus();
    });
    input.addEventListener("input", () => {
      setNotice(notice);
      update();
    });
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      const text = input.value.trim();
      if (!modal.open || pending || messages.length >= maxTurns || !text || Array.from(text).length > 600) return;
      // Reset and logout replace the array, invalidating any in-flight preview.
      const session = messages;
      pending = true;
      setNotice(notice);
      update();
      try {
        const result = await request("/api/owner/experience/conversation", "POST", { messages: [...session, text], use_model: useModel.checked });
        if (messages !== session) return;
        if (!result || !Object.hasOwn(labels, result.route) ||
            (result.route !== "no_reply" && !result.reply?.trim())) {
          throw new Error("没有收到完整的演练结果，请重试。");
        }
        const answer = messageBubble({
          role: "agent", text: result.route === "no_reply" ? "这条消息无需回复。" : result.reply
        });
        answer.querySelector(".inbox-message-label").textContent = [labels[result.route], modelLabel(result.model_intent,result.reply)].filter(Boolean).join(" · ");
        log.append(messageBubble({ role: "customer", text }), answer);
        messages.push(text);
        useModel.checked = false;
        input.value = "";
      } catch (error) {
        if (session === messages) setNotice(notice, error.message, true);
      } finally {
        if (session === messages) {
          pending = false;
          update();
          if (modal.open) {
            log.scrollTop = log.scrollHeight;
            (input.hidden ? reset : input).focus();
          }
        }
      }
    });
    update();
    return clear;
  }

  function setupReplyUsage() {
    const modal = byID("reply-usage-dialog");
    const choices = modal.querySelectorAll("[data-usage-scope]");
    const status = byID("reply-usage-status");
    const retry = byID("reply-usage-retry");
    const results = byID("reply-usage-results");
    const percent = new Intl.NumberFormat("zh-CN", { style: "percent", maximumFractionDigits: 1 });
    let revision = 0;
    let scope = "live";

    function clear() {
      revision++;
      results.replaceChildren();
      status.textContent = "";
      retry.hidden = true;
    }

    function render(report) {
      const total = report.unchanged + report.edited + report.handoff;
      if (!total) {
        status.textContent = scope === "live" ? "近 30 天暂无正式审核记录。" : "近 30 天暂无演练审核记录。";
        return;
      }
      status.textContent = "占比按已审核的 " + total + " 条草稿计算，含转人工。";
      const totals = el("dl", "", "reply-usage-totals");
      for (const [label, value] of [["原样批准", report.unchanged], ["修改后批准", report.edited], ["转人工", report.handoff]]) {
        const group = el("div");
        const amount = el("dd");
        amount.append(el("strong", String(value)), el("span", percent.format(value / total), "hint"));
        group.append(el("dt", label), amount);
        totals.append(group);
      }
      results.append(totals);
      if (!report.examples.length) return;
      results.append(el("h3", "最近的修改"));
      for (const example of report.examples) {
        const item = el("article");
        const time = el("time", formatDate(example.at), "hint");
        time.dateTime = example.at;
        item.append(time);
        for (const [label, text] of [["原稿", example.original], ["批准稿", example.approved]]) {
          const line = el("div");
          line.append(el("span", label, "hint"), el("p", text, "preserve"));
          item.append(line);
        }
        results.append(item);
      }
    }

    async function load(next) {
      clear();
      const run = revision;
      scope = next;
      for (const choice of choices) choice.setAttribute("aria-pressed", String(choice.dataset.usageScope === scope));
      status.textContent = "正在读取审核记录…";
      try {
        const report = await request("/api/owner/reply-usage?scope=" + scope);
        if (run === revision && modal.open) render(report);
      } catch (error) {
        if (run !== revision || !modal.open) return;
        status.textContent = error.message;
        retry.hidden = false;
      }
    }

    byID("open-reply-usage").addEventListener("click", () => {
      modal.showModal();
      load("live");
    });
    for (const choice of choices) {
      choice.addEventListener("click", () => {
        if (choice.dataset.usageScope !== scope) load(choice.dataset.usageScope);
      });
    }
    retry.addEventListener("click", () => load(scope));
    modal.addEventListener("close", () => { if (!modal.open) clear(); });
    return clear;
  }

  function renderCard(id) {
    const item = summary.get(id) || previews.get(id)?.conversation;
    if (!item) return null;
    const detail = previews.get(id);
    const fingerprint = JSON.stringify([item, detail?.messages, pinned.includes(id)]);
    const previous = cards.get(id);
    if (previous?.fingerprint === fingerprint) return previous.node;
    const card = el("article", "", "inbox-card");
    card.dataset.inboxId = id;
    card.dataset.priority = item.priority || "normal";

    const header = el("header", "", "inbox-card-header");
    const contact = el("div", "", "inbox-contact");
    contact.append(el("h3", titleFor(item)), el("p", identityFor(item), "inbox-meta"));
    const pin = control(pinned.includes(id) ? "取消固定" : "固定", () => togglePin(id, false), "inbox-text-button");
    pin.setAttribute("aria-label", (pinned.includes(id) ? "取消固定 " : "固定 ") + titleFor(item));
    pin.setAttribute("aria-pressed", String(pinned.includes(id)));
    header.append(avatarFor(item), contact, pin);

    const content = el("div", "", "inbox-card-chat");
    const messages = (detail?.messages || []).filter((message) => {
      if (!message.text || message.role === "system") return false;
      return item.reason !== "handoff" || message.role !== "agent" || ["handoff", "agent_sent"].includes(message.status);
    }).slice(-2);
    if (messages.length) {
      for (const message of messages) content.append(messageBubble(message, true));
    } else if (item.preview) {
      const message = { role: "customer", text: item.preview };
      content.append(el("p", message.text, "inbox-card-snippet"));
    } else {
      content.append(el("p", detail ? "还没有聊天记录。" : "正在读取最近消息…", "inbox-meta"));
    }

    const foot = el("footer", "", "inbox-card-footer");
    const open = control("查看会话", () => showConversation(id, open), "inbox-card-open");
    open.setAttribute("aria-label", "查看会话 " + titleFor(item));
    const indicators = el("div", "", "inbox-card-indicators");
    if (item.priority && item.priority !== "normal") indicators.append(priorityFor(item));
    indicators.append(badgeFor(item));
    foot.append(indicators, open);
    card.append(header, content, foot);
    cards.set(id, { fingerprint, node: card });
    return card;
  }

  function displayCards() {
    const container = byID("inbox-focus-cards");
    const tabs = byID("inbox-focus-tabs");
    const empty = byID("inbox-focus-empty");
    const nodes = focusIDs.map(renderCard).filter(Boolean);
    const visibleIDs = nodes.map((node) => node.dataset.inboxId);
    if (!visibleIDs.includes(focusSelection)) focusSelection = visibleIDs[0] || "";
    for (const node of nodes) {
      node.dataset.mobileSelected = String(node.dataset.inboxId === focusSelection);
    }
    for (const child of Array.from(container.children)) if (!nodes.includes(child)) child.remove();
    for (const [index, node] of nodes.entries()) {
      if (container.children[index] !== node) container.insertBefore(node, container.children[index] || null);
    }
    container.hidden = nodes.length === 0;
    empty.hidden = nodes.length > 0;
    if (!nodes.length) empty.textContent = version ? "还没有客户会话。收到咨询后会显示在这里。" : "正在读取客户会话…";
    tabs.hidden = nodes.length < 2;
    if (tabs.dataset.current !== focusSelection || tabs.dataset.ids !== visibleIDs.join(",")) {
      tabs.dataset.current = focusSelection;
      tabs.dataset.ids = visibleIDs.join(",");
      tabs.replaceChildren(...nodes.map((node) => {
        const id = node.dataset.inboxId;
        const choose = control(titleFor(summary.get(id) || previews.get(id).conversation), () => {
          focusSelection = id;
          displayCards();
          tabs.querySelector('[aria-pressed="true"]')?.focus();
          primeCards();
        }, "inbox-focus-tab");
        choose.setAttribute("aria-pressed", String(id === focusSelection));
        return choose;
      }));
    }
  }

  function renderList() {
    const list = byID("inbox-list");
    const focusedID = list.contains(document.activeElement) ? document.activeElement?.dataset.inboxId : null;
    list.replaceChildren(...rows.map((item) => {
      const row = el("li");
      const open = control("", () => showConversation(item.id, open), "inbox-row");
      open.dataset.inboxId = item.id;
      open.dataset.priority = item.priority || "normal";
      open.setAttribute("aria-controls", "inbox-conversation");
      if (openedID === item.id) open.setAttribute("aria-current", "true");
      const person = el("span", "", "inbox-person");
      const name = el("span", "", "inbox-person-name");
      name.append(el("strong", titleFor(item)));
      if (item.unread) name.append(el("span", "未读", "inbox-unread"));
      person.append(name, el("span", identityFor(item), "inbox-meta"));
      const handling = el("span", "", "inbox-handling");
      handling.append(badgeFor(item));
      const stage = businessStages[item.status];
      if (stage) handling.append(el("span", stage, "inbox-meta"));
      const preview = el("span", item.preview || "暂无消息", "inbox-row-preview");
      if (item.preview) preview.title = item.preview;
      const time = el("time", formatDate(item.updated_at), "inbox-time");
      if (item.updated_at) time.dateTime = item.updated_at;
      open.append(avatarFor(item), person, handling, preview, priorityFor(item, true), time);
      row.append(open);
      return row;
    }));
    if (focusedID) (list.querySelector('[data-inbox-id="' + CSS.escape(focusedID) + '"]') || byID("inbox-list-heading")).focus({ preventScroll: true });
    const empty = byID("inbox-list-empty");
    empty.hidden = rows.length > 0;
    const emptyByFilter = { attention: "目前没有需要你处理的会话。", urgent: "目前没有紧急会话。", unread: "目前没有未读会话。", handled: "目前没有已处理的会话。" };
    empty.textContent = search.value.trim() ? "没有找到符合条件的会话。" : emptyByFilter[filter] || "还没有客户会话。";
    byID("inbox-more").hidden = !cursor;
  }

  function fillFocus(candidates = null) {
    const ids = [...new Set([...pinned, ...(candidates ? candidates.map((item) => item.id) : focusIDs)])];
    focusIDs = ids.slice(0, maxWindows);
    for (const id of cards.keys()) if (!focusIDs.includes(id)) cards.delete(id);
    for (const id of previews.keys()) if (!focusIDs.includes(id)) previews.delete(id);
    displayCards();
    primeCards();
  }

  function togglePin(id, fromDialog) {
    if (pinned.includes(id)) {
      pinned = pinned.filter((value) => value !== id);
    } else if (pinned.length < maxWindows) {
      pinned = [id, ...pinned];
      if (fromDialog && !focusIDs.includes(id)) focusSelection = id;
    } else {
      const text = "已固定 3 个会话。先取消一个固定即可换入。";
      if (fromDialog) dialogueNotice(text, true);
      else shellNotice(text, true);
      return;
    }
    savePins();
    fillFocus();
    updateDialogPin();
    if (!fromDialog) {
      shellNotice();
      const card = cards.get(id)?.node;
      card?.querySelector(".inbox-text-button")?.focus();
    }
  }

  async function loadList({ append = false, live = false, changedIDs = [] } = {}) {
    const run = ++listRun;
    const session = generation;
    const args = new URLSearchParams({ q: search.value.trim(), limit });
    if (filter === "urgent") args.set("priority", "urgent");
    else if (filter === "unread") args.set("unread", "true");
    else args.set("state", filter);
    if (append && cursor) args.set("cursor", cursor);
    const result = await request(base + "?" + args);
    if (!active || run !== listRun || session !== generation) return;
    const items = result.items || [];
    const changed = new Set(changedIDs);
    for (const item of items) summary.set(item.id, item);
    const seen = new Set(items.map((item) => item.id));
    if (append) {
      const existing = new Set(rows.map((item) => item.id));
      rows = [...rows, ...items.filter((item) => !existing.has(item.id))];
    } else if (live && rows.length > limit) {
      rows = [...items, ...rows.slice(limit).filter((item) => !seen.has(item.id) && !changed.has(item.id))];
    } else {
      rows = items;
    }
    if (!live || rows.length <= limit) cursor = result.next_cursor || "";
    if (!version) version = String(result.version ?? "0");
    renderList();
    fillFocus(filter === "all" && !search.value.trim() ? rows : null);
    for (const id of summary.keys()) {
      if (!focusIDs.includes(id) && id !== openedID && !rows.some((item) => item.id === id)) summary.delete(id);
    }
  }

  async function updatePreview(id) {
    if (reads.has(id)) return reads.get(id);
    const session = generation;
    const task = request(detailPath(id) + "?limit=8").then((detail) => {
      if (!active || session !== generation || reads.get(id) !== task || !focusIDs.includes(id)) return;
      previews.set(id, detail);
      if (detail.conversation) summary.set(id, detail.conversation);
      displayCards();
    }).catch((error) => {
      if (!active || session !== generation || reads.get(id) !== task) return;
      if (error.status === 404) {
        summary.delete(id);
        pinned = pinned.filter((value) => value !== id);
        savePins();
        focusIDs = focusIDs.filter((value) => value !== id);
        fillFocus(rows.filter((item) => item.id !== id));
      }
    }).finally(() => {
      if (reads.get(id) === task) reads.delete(id);
    });
    reads.set(id, task);
    return task;
  }

  function primeCards() {
    if (!active || document.hidden || !byID("inbox-focus").open) return;
    const visible = [focusSelection];
    for (const id of focusIDs) {
      if ((visible.includes(id) || !summary.has(id)) && !previews.has(id)) updatePreview(id);
    }
  }

  function invalidate(ids, reset) {
    const changed = new Set(ids);
    for (const id of new Set([...previews.keys(), ...reads.keys()])) {
      if (reset || changed.has(id)) {
        previews.delete(id);
        reads.delete(id);
      }
    }
  }

  function schedule(delay = interval) {
    clearTimeout(tick);
    if (active && !document.hidden) tick = setTimeout(poll, delay);
  }

  async function poll() {
    const session = generation;
    if (!active || document.hidden || pollingGeneration === session) return;
    pollingGeneration = session;
    try {
      if (!version) {
        await loadList();
      } else {
        const change = await request(base + "/updates?after=" + encodeURIComponent(version));
        if (!active || session !== generation) return;
        const current = String(change.version ?? version);
        if (current !== version || change.reset) {
          const ids = change.changed_ids || [];
          invalidate(ids, change.reset);
          await Promise.all([
            loadList({ live: true, changedIDs: ids }),
            showing() && openedID && (change.reset || !ids.length || ids.includes(openedID))
              ? Promise.all([loadDialog(false), loadConsultContext(openedID, { force: true })]) : null
          ]);
          if (!active || session !== generation) return;
          version = current;
        } else if (showing() && replyEdits.get(openedID)?.draftID === openedReview?.id && openedReview?.actions?.includes("approve") && !working.has(openedID)) {
          await loadDialog(false);
        }
      }
      if (active && session === generation) {
        primeCards();
        updateStatus("current");
      }
    } catch {
      if (active && session === generation) updateStatus("retry");
    } finally {
      if (pollingGeneration === session) pollingGeneration = -1;
      if (active && session === generation) schedule();
    }
  }

  function updateDialogPin() {
    if (!openedID) return;
    byID("inbox-dialog-pin").textContent = pinned.includes(openedID) ? "取消固定" : "放到重点会话";
  }

  function renderDialogMessages() {
    const merged = new Map([...olderMessages, ...(opened?.messages || [])].map((message) => [message.id, message]));
    const messages = [...merged.values()].filter((message) => message.text);
    chat.replaceChildren(...messages.map((message) => messageBubble(message)));
    if (!messages.length) chat.append(el("p", "还没有聊天记录。", "inbox-empty"));
    byID("inbox-older").hidden = !olderCursor;
  }

  function renderDraft() {
    const box = byID("inbox-draft");
    const item = opened?.conversation;
    const draft = openedReview;
    const wechat = opened?.wechat;
    const revision = JSON.stringify([draft, item?.reason, item?.status, item?.owner_paused, wechat]);
    if (checkedRevision === revision) return;
    checkedRevision = revision;
    box.replaceChildren();
    if (!item) return;
    const edit = replyEdits.get(openedID);
    const mayApprove = draft?.basis_current !== false && draft?.actions?.includes("approve");
    const editing = mayApprove && edit?.draftID === draft.id;
    if (edit && !editing && edit.text.trim() !== edit.original.trim()) {
      const saved = el("details", "", "inbox-draft-sources");
      saved.append(el("summary", "查看未提交的修改"), el("p", edit.text, "preserve"));
      box.append(saved);
    }
    if (wechat) box.append(wechatControls(wechat, item));
    const stopped = ["closed", "do_not_contact", "operator_sent", "agent_sent", "acknowledged", "no_reply"].includes(item.reason);
    if (stopped) {
      if (item.status === "completed" && !wechat) {
        const repeat = control("新建复约咨询", () => beginRepeatConsultation(repeat), "primary");
        const context = el("div", "", "inbox-draft-controls");
        context.append(el("p", "原咨询已交付", "inbox-draft-state"), repeat);
        box.append(context);
      } else {
        box.append(el("p", reason(item)[0], "inbox-draft-state"));
      }
      return;
    }
    if (!wechat) {
      const pause = !item.owner_paused;
      const ownership = el("div", "", "inbox-channel");
      const status = item.owner_paused ? "你正在接待" : "接待方式";
      const toggle = control(pause ? "我来接手" : "恢复助手协作", () => setPause(toggle, pause, false));
      ownership.append(el("strong", status), toggle);
      box.append(ownership);
    }
    if (wechat?.human_paused || item.owner_paused) {
      box.append(el("p", "助手已暂停这段会话。请在原渠道回复客户。", "inbox-draft-state"));
      return;
    }
    if (!draft || draft.basis_current === false) {
      if (item.status === "handoff") {
        box.append(el("p", "这条咨询已转人工。推进业务后，可以继续使用助手。", "inbox-draft-state"));
        return;
      }
      box.append(draftControls(draft ? "客户消息或资料有更新，可以重新拟稿。" : "用这条消息和已发布的资料拟一份回复。"));
      return;
    }
    if (wechat && (wechat.draft_id === draft.id || !wechat.draft_id) && wechatStatuses[wechat.send_status]) return;
    if (draft.status === "handoff" || draft.route === "handoff" || item.reason === "handoff") {
      box.append(el("p", "这条消息需要人工处理", "inbox-draft-state"));
      if (draft.reply) box.append(el("p", draft.reply, "preserve"));
      return;
    }
    const actions = el("div", "", "actions");
    const approvalStatus = draft.edited ? "已批准 · 人工修改 · 未发出" : "已批准 · 未发出";
    box.append(el("p", draft.status === "approved" ? approvalStatus : "助手草稿 · 待你审核", "inbox-draft-state"));
    if (draft.model_intent) box.append(el("p", modelLabel(draft.model_intent,draft.original_reply || draft.reply), "inbox-meta"));
    if (editing) box.append(replyEditor(edit));
    else if (draft.reply) box.append(el("p", draft.reply, "preserve"));
    const original = draft.edited ? draft.original_reply : "";
    const refs = (draft.references || []).map((ref) => {
      const location = [ref.sheet, ref.line ? `第 ${ref.line} 行` : "", ref.page ? `第 ${ref.page} 页` : ""].filter(Boolean).join(" ");
      return [ref.title, ref.filename, location].filter(Boolean).join(" · ");
    }).filter(Boolean);
    if (refs.length || original) {
      const sources = el("details", "", "inbox-draft-sources");
      sources.append(el("summary", original ? "查看助手原稿和依据" : "查看回复依据"));
      if (original) sources.append(el("p", original, "preserve"));
      if (refs.length) {
        const labels = el("ul");
        labels.append(...refs.map((name) => el("li", name)));
        sources.append(labels);
      }
      box.append(sources);
    }
    if (mayApprove && !editing) {
      const approve = control("批准回复", () => mutateDraft(approve, "approve"), "primary");
      const change = control("编辑回复", () => {
        if (working.has(openedID)) return;
        replyEdits.set(openedID, { draftID: draft.id, original: draft.reply || "", text: draft.reply || "" });
        checkedRevision = "";
        renderDraft();
        box.querySelector("textarea")?.focus();
      });
      actions.append(approve, change);
    }
    if (draft.status === "approved" && draft.reply) {
      if (wechat?.available) {
        const send = control("发送到微信客服", () => mutateDraft(send, "wechat_send"), "primary");
        actions.append(send);
      }
      if (draft.actions?.includes("copy")) {
        const copy = control("复制已审核回复", () => copyApproved(copy), wechat?.available ? "secondary" : "primary");
        actions.append(copy);
      }
      if (!wechat && draft.actions?.includes("copy")) {
        const confirm = control("记录已在原渠道发出", () => mutateDraft(confirm, "sent"));
        actions.append(confirm);
      }
    }
    if (actions.children.length) box.append(actions);
    box.append(draftOptions(true));
  }

  function replyEditor(edit) {
    const form = el("form", "", "inbox-reply-editor");
    const input = el("textarea");
    input.rows = 4;
    input.value = edit.text;
    const status = el("p", "", "inbox-meta");
    status.setAttribute("role", "status");
    const approve = control("批准回复", null, "primary");
    approve.type = "submit";
    const cancel = control("取消编辑", () => {
      replyEdits.delete(openedID);
      checkedRevision = "";
      renderDraft();
      byID("inbox-draft").querySelector(".actions .primary")?.focus();
    });
    const actions = el("div", "", "actions");
    actions.append(approve, cancel);
    form.append(label("回复内容", input), status, actions);
    function validate() {
      const text = input.value.trim();
      const tooLong = replyEncoder.encode(text).length > replyByteLimit;
      status.textContent = tooLong ? "回复超过 2048 字节，请缩短后再批准。" : "";
      input.setAttribute("aria-invalid", String(tooLong));
      approve.disabled = !text || tooLong || working.has(openedID);
      return !approve.disabled;
    }
    input.addEventListener("input", () => {
      edit.text = input.value;
      validate();
    });
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (!validate() || openedReview?.id !== edit.draftID) return;
      input.disabled = true;
      cancel.disabled = true;
      try {
        await mutateDraft(approve, "approve", edit);
      } finally {
        input.disabled = false;
        cancel.disabled = false;
        validate();
      }
    });
    validate();
    return form;
  }

  async function beginRepeatConsultation(button) {
    const id = openedID;
    const selection = selectionRun;
    button.disabled = true;
    dialogueNotice();
    try {
      const { lead, events } = await request(leadPath(id));
      if (!sameSelection(id, selection)) return;
      if (lead.status !== "completed" || opened?.wechat) {
        dialogueNotice("原咨询状态已更新，请重新查看后再记录复约。", true);
        return;
      }
      const deliveredAt = Date.parse(events?.findLast((event) => event.action === "complete")?.created_at);
      const latest = opened?.messages?.findLast((message) => message.role === "customer" && message.text);
      const newMessage = latest && Date.parse(latest.created_at) > deliveredAt ? latest.text : "";
      openLeadForm(lead, newMessage);
    } catch (error) {
      if (sameSelection(id, selection)) dialogueNotice(error.message, true);
    } finally {
      button.disabled = false;
    }
  }

  function draftOptions(canRegenerate = false) {
    const advanced = el("details", "", "inbox-draft-sources");
    const model = control("使用模型识别并拟稿", () => mutateDraft(model, "generate_model"));
    const actions = el("div", "", "actions");
    if (canRegenerate) {
      const regenerate = control("重新拟回复", () => mutateDraft(regenerate, "generate"));
      actions.append(regenerate);
    }
    actions.append(model);
    advanced.append(el("summary", "更多拟稿选项"), el("p", "远程模型仅接收本条消息。本机摄影模型还可读取本会话最近两条拍摄需求。", "inbox-meta"), actions);
    return advanced;
  }

  function draftControls(message) {
    const group = el("div", "", "inbox-draft-controls");
    const generate = control("让助手拟回复", () => mutateDraft(generate, "generate"), "primary");
    group.append(el("p", message, "inbox-meta"), generate, draftOptions());
    return group;
  }

  function wechatControls(channel, item) {
    const region = el("div", "", "inbox-channel");
    const detail = el("div", "", "inbox-channel-detail");
    const title = channel.simulated ? "微信客服 · 模拟渠道" : "微信客服";
    const status = wechatStatuses[channel.send_status];
    detail.append(el("strong", title));
    if (status) {
      detail.append(el("p", status, "inbox-channel-result"));
      if (channel.send_status === "uncertain") detail.append(el("p", "请到原渠道核实这条消息的结果。", "inbox-meta"));
    }
    if (wechatReasons[channel.reason]) detail.append(el("p", wechatReasons[channel.reason], "inbox-meta"));
    region.append(detail);
    if (!channel.native_paused && item.status !== "handoff" && !["closed", "do_not_contact"].includes(item.reason)) {
      const pause = !channel.owner_paused;
      const button = control(pause ? "我来接手" : "恢复助手协作", () => setPause(button, pause, true));
      region.append(button);
    }
    return region;
  }

  async function loadDialog(markAsSeen = true) {
    const id = openedID;
    if (!id || !showing()) return;
    const run = ++detailRun;
    try {
      const [data, validation] = await Promise.all([
        request(detailPath(id)),
        request(leadPath(id) + "/reply")
      ]);
      if (!showing() || run !== detailRun || id !== openedID) return;
      const changed = JSON.stringify(opened?.messages) !== JSON.stringify(data.messages);
      if (!opened || !olderMessages.length) olderCursor = data.next_cursor || "";
      opened = data;
      openedReview = validation.draft;
      const item = data.conversation;
      summary.set(id, item);
      byID("inbox-dialog-name").textContent = titleFor(item);
      byID("inbox-dialog-meta").replaceChildren(
        el("span", identityFor(item) + " · " + reason(item)[0]), priorityFor(item, true)
      );
      byID("inbox-record-panel").hidden = Boolean(data.wechat);
      if (changed) {
        const history = chat.parentElement;
        const atEnd = !chat.querySelector(".inbox-message") || history.scrollHeight - history.scrollTop - history.clientHeight < 42;
        renderDialogMessages();
        if (atEnd) history.scrollTop = history.scrollHeight;
      }
      renderDraft();
      updateDialogPin();
      displayCards();
      if ((markAsSeen || changed) && item.unread && item.seen_through && !document.hidden) {
        await request(detailPath(id) + "/seen", "PUT", { through: item.seen_through });
        if (!active || run !== detailRun || openedID !== id) return;
        if (filter === "unread") rows = rows.filter((entry) => entry.id !== id || entry.seen_through !== item.seen_through);
        else rows = rows.map((entry) => entry.id === id && entry.seen_through === item.seen_through ? { ...entry, unread: false } : entry);
        renderList();
      }
    } catch (error) {
      if (showing() && run === detailRun && openedID === id) dialogueNotice(error.message, true);
    }
  }

  function paintSelection() {
    for (const row of byID("inbox-list").querySelectorAll(".inbox-row")) {
      if (row.dataset.inboxId === openedID) row.setAttribute("aria-current", "true");
      else row.removeAttribute("aria-current");
    }
  }

  async function showConversation(id, trigger = null) {
    if (!active || !id) return;
    selectionRun++;
    openedID = id;
    state.leadID = id;
    opened = null;
    openedReview = null;
    olderCursor = "";
    olderMessages = [];
    checkedRevision = "";
    lastFocused = trigger;
    paintSelection();
    const history = chat.parentElement;
    history.scrollTop = 0;
    byID("inbox-record-panel").open = false;
    byID("inbox-record-panel").hidden = true;
    const form = byID("inbox-record-message");
    form.reset();
    bodyKeys.delete(form);
    byID("inbox-dialog-name").textContent = summary.has(id) ? titleFor(summary.get(id)) : "客户会话";
    byID("inbox-dialog-meta").textContent = "正在读取…";
    byID("inbox-draft").replaceChildren();
    byID("inbox-older").hidden = true;
    chat.replaceChildren(el("p", "正在读取聊天记录…", "inbox-empty"));
    dialogueNotice();
    byID("consult-prompt").hidden = true;
    dialog.hidden = false;
    byID("consult-grid").dataset.panel = "detail";
    if (narrow.matches) {
      byID("consult-back").focus({ preventScroll: true });
      byID("consult-grid").scrollIntoView({ block: "start" });
    }
    await Promise.all([loadDialog(), loadConsultContext(id)]);
  }

  function closeConversation() {
    openedID = "";
    state.leadID = "";
    opened = null;
    openedReview = null;
    olderMessages = [];
    olderCursor = "";
    selectionRun++;
    detailRun++;
    dialog.hidden = true;
    byID("consult-prompt").hidden = false;
    byID("consult-grid").dataset.panel = "list";
    clearConsultContext();
    paintSelection();
  }

  async function refreshConversation(id) {
    if (!active || !id) return;
    invalidate([id], false);
    await Promise.all([
      showing() && openedID === id ? loadDialog(false) : null,
      openedID === id ? loadConsultContext(id, { force: true }) : null,
      loadList({ live: true, changedIDs: [id] }).catch((error) => {
        if (active) shellNotice(error.message, true);
      })
    ]);
  }

  async function runRoomAction(button, job, done = "", refreshOnConflict = false) {
    const id = openedID;
    if (!showing() || !id || working.has(id)) return;
    const selection = selectionRun;
    working.add(id);
    button.disabled = true;
    dialogueNotice();
    try {
      await job(id);
      bodyKeys.delete(button);
      if (sameSelection(id, selection)) {
        await refreshConversation(id);
        if (sameSelection(id, selection)) dialogueNotice(done);
      } else {
        refresh();
      }
    } catch (error) {
      if (refreshOnConflict && error.status === 409 && sameSelection(id, selection)) await refreshConversation(id);
      if (sameSelection(id, selection)) dialogueNotice(error.message, true);
    } finally {
      working.delete(id);
      button.disabled = false;
    }
  }

  function mutateDraft(button, action, edit = null) {
    const draft = openedReview;
    const generating = action === "generate" || action === "generate_model";
    if (!generating && !draft?.id) return;
    const id = openedID;
    const paths = {
      generate: leadPath(id) + "/reply",
      generate_model: leadPath(id) + "/reply",
      approve: leadPath(id) + "/reply/approve",
      sent: detailPath(id) + "/sent",
      wechat_send: detailPath(id) + "/wechat/send"
    };
    const done = {
      generate: "助手已处理这条消息。",
      generate_model: "助手已处理这条消息。",
      approve: "已批准回复，等待发出。",
      sent: "已记录这条回复由你在原渠道发出。"
    };
    const payload = generating ? (action === "generate_model" ? { use_model: true } : {}) : { draft_id: draft.id };
    if (edit && edit.text.trim() !== edit.original.trim()) payload.edited_reply = edit.text.trim();
    return runRoomAction(button, async () => {
      await request(paths[action], "POST", requestBody(edit || button, payload));
      if (edit && replyEdits.get(id) === edit) replyEdits.delete(id);
    }, done[action], action === "approve");
  }

  function setPause(button, paused, wechat) {
    const path = detailPath(openedID) + (wechat ? "/wechat/pause" : "/pause");
    return runRoomAction(button, () => request(path, "PUT", { paused }), paused ? "已由你接手。" : "已恢复助手协作。");
  }

  async function copyApproved(button) {
    if (!showing() || working.has(openedID) || !openedID || !openedReview?.id) return;
    const id = openedID;
    const selection = selectionRun;
    const expected = openedReview.id;
    button.disabled = true;
    try {
      const { draft } = await request(leadPath(id) + "/reply");
      if (!sameSelection(id, selection)) return;
      if (draft?.id !== expected || draft.status !== "approved" || draft.basis_current === false || !draft.actions?.includes("copy")) {
        await loadDialog();
        if (sameSelection(id, selection)) dialogueNotice("草稿依据已更新，请核对最新回复。", true);
        return;
      }
      await navigator.clipboard.writeText(draft.reply);
      if (sameSelection(id, selection)) dialogueNotice("已复制 · 等待原渠道发出");
    } catch {
      if (sameSelection(id, selection)) dialogueNotice("暂时无法复制，可以在草稿中选中文字。", true);
    } finally {
      button.disabled = false;
    }
  }

  function retryList() {
    loadList().catch((error) => {
      if (active) shellNotice(error.message, true);
    });
  }

  function refresh() {
    if (!active) return;
    schedule(0);
  }

  function start() {
    if (active) return;
    active = true;
    generation++;
    if (!version) updateStatus("loading");
    schedule(0);
  }

  function stop(reset = false) {
    if (active) generation++;
    active = false;
    clearTimeout(tick);
    clearTimeout(queryTick);
    closeConversation();
    if (!reset) return;
    replyEdits.clear();
    resetReplyUsage();
    resetSimulation();
    chat.replaceChildren();
    byID("inbox-draft").replaceChildren();
    byID("inbox-dialog-name").textContent = "客户会话";
    byID("inbox-dialog-meta").replaceChildren();
    byID("inbox-record-message").reset();
    dialogueNotice();
    version = "";
    filter = "all";
    search.value = "";
    rows = [];
    cursor = "";
    focusIDs = [];
    focusSelection = "";
    summary.clear();
    previews.clear();
    cards.clear();
    reads.clear();
    byID("inbox-focus-tabs").replaceChildren();
    delete byID("inbox-focus-tabs").dataset.ids;
    for (const node of document.querySelectorAll("[data-inbox-filter]")) node.setAttribute("aria-pressed", String(node.dataset.inboxFilter === "all"));
    renderList();
    displayCards();
    updateStatus("loading");
    shellNotice();
  }

  for (const option of document.querySelectorAll("[data-inbox-filter]")) {
    option.addEventListener("click", () => {
      if (option.dataset.inboxFilter === filter) return;
      filter = option.dataset.inboxFilter;
      listRun++;
      cursor = "";
      clearTimeout(queryTick);
      shellNotice();
      for (const node of document.querySelectorAll("[data-inbox-filter]")) node.setAttribute("aria-pressed", String(node === option));
      retryList();
    });
  }

  search.addEventListener("input", () => {
    listRun++;
    cursor = "";
    clearTimeout(queryTick);
    queryTick = setTimeout(retryList, 220);
  });

  byID("inbox-more").addEventListener("click", async (event) => {
    const button = event.currentTarget;
    if (button.disabled) return;
    button.disabled = true;
    try { await loadList({ append: true }); }
    catch (error) { if (active) shellNotice(error.message, true); }
    finally { button.disabled = false; }
  });

  byID("inbox-older").addEventListener("click", async (event) => {
    const id = openedID;
    const selection = selectionRun;
    const button = event.currentTarget;
    if (!showing() || !id || !olderCursor || button.disabled) return;
    button.disabled = true;
    try {
      const data = await request(detailPath(id) + "?before=" + encodeURIComponent(olderCursor));
      if (!sameSelection(id, selection)) return;
      const history = chat.parentElement;
      const height = history.scrollHeight;
      olderMessages = [...(data.messages || []), ...olderMessages];
      olderCursor = data.next_cursor || "";
      renderDialogMessages();
      history.scrollTop += history.scrollHeight - height;
    } catch (error) {
      if (sameSelection(id, selection)) dialogueNotice(error.message, true);
    } finally { button.disabled = false; }
  });

  bindForm(byID("inbox-record-message"), async (form, { note }) => {
    const id = openedID;
    const selection = selectionRun;
    if (!showing() || !id) return;
    try {
      await request(leadPath(id) + "/followup-events", "POST", requestBody(form, { kind: "customer_reply", note }));
      if (sameSelection(id, selection)) {
        form.reset();
        byID("inbox-record-panel").open = false;
        await refreshConversation(id);
        if (sameSelection(id, selection)) dialogueNotice("客户消息已记录。");
      } else refresh();
    } catch (error) {
      if (sameSelection(id, selection)) throw error;
    }
  }, (error) => dialogueNotice(error.message, true));

  byID("inbox-dialog-pin").addEventListener("click", () => {
    if (openedID) togglePin(openedID, true);
  });
  byID("inbox-focus").addEventListener("toggle", primeCards);
  byID("consult-context-jump").addEventListener("click", () => {
    byID("lead-detail").scrollIntoView({ block: "start" });
    byID("lead-detail").focus({ preventScroll: true });
  });
  byID("consult-back").addEventListener("click", () => {
    byID("consult-grid").dataset.panel = "list";
    if (lastFocused?.isConnected) lastFocused.focus();
    else (byID("inbox-list").querySelector('[aria-current="true"]') || byID("inbox-list-heading")).focus();
  });

  document.addEventListener("visibilitychange", () => {
    if (document.hidden) clearTimeout(tick);
    else if (active) schedule(0);
  });
  narrow.addEventListener("change", () => {
    if (showing() && !opened) loadDialog();
  });

  window.CustomerInbox = {
    start, stop, refresh, showConversation, refreshConversation, describe,
    contactName: (id) => summary.get(id)?.contact
  };
  if (state.view === "leads") start();
})();
