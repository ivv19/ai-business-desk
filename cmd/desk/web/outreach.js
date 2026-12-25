(() => {
  const path = "/api/owner/outreach";
  const view = byID("view-outreach");
  const editor = byID("outreach-editor");
  const form = byID("outreach-form");
  const notice = byID("outreach-notice");
  const list = byID("outreach-list");
  const period = byID("outreach-period");
  const scopeButtons = [...view.querySelectorAll("[data-outreach-scope]")];
  const counts = [...view.querySelectorAll("[data-outreach-stage]")];
  const previous = byID("outreach-previous");
  const next = byID("outreach-next");
  const clear = byID("outreach-clear");
  const pageSize = 20;
  const labels = {
    review: "待核对", ready: "可在原帖回应一次", contacted: "已登记首联，等待回复",
    replied: "客户已回复", declined: "客户已拒绝", closed: "已结束"
  };
  const filters = { scope: "live", stage: "", offset: 0 };
  const expanded = new Set();
  let editing = "";
  let version = 0;

  function resetEditor() {
    editing = "";
    form.reset();
    form.elements.source_url.readOnly = false;
    setNotice(form.querySelector(".notice"));
  }

  function showEditor(title) {
    byID("outreach-editor-heading").textContent = title + (filters.scope === "test" ? "（演练）" : "");
    editor.showModal();
  }

  function beginEdit(item) {
    editing = item.id;
    for (const name of ["source_url", "demand", "service", "next_question"]) form.elements[name].value = item[name];
    for (const name of ["invited", "channel_allows", "service_fits"]) {
      form.elements[name].checked = item[name];
    }
    form.elements.valid_until.value = new Date(Date.parse(item.valid_until) + 8 * 3600000).toISOString().slice(0, 16);
    form.elements.source_url.readOnly = true;
    setNotice(form.querySelector(".notice"));
    showEditor("编辑核对结果");
    form.elements.demand.focus();
  }

  function updateControls() {
    for (const item of scopeButtons) item.setAttribute("aria-pressed", String(item.dataset.outreachScope === filters.scope));
    for (const item of counts) item.setAttribute("aria-pressed", String(item.dataset.outreachStage === filters.stage));
    clear.hidden = !filters.stage;
  }

  async function load() {
    const current = ++version;
    const params = new URLSearchParams({ ...filters, period: period.value });
    try {
      const { items, totals, has_more: hasMore } = await request(`${path}?${params}`);
      if (version !== current || workspace.hidden || view.hidden) return;
      if (!items.length && filters.offset) {
        filters.offset = Math.max(0, filters.offset - pageSize);
        return load();
      }
      list.replaceChildren(...items.map(renderItem));
      for (const item of counts) item.querySelector("strong").textContent = totals[item.dataset.outreachStage].toLocaleString("zh-CN");
      previous.disabled = filters.offset === 0;
      next.disabled = !hasMore;
      byID("outreach-pagination").hidden = previous.disabled && !hasMore;
      const empty = filters.stage ? "这段时间还没有符合条件的记录。" :
        filters.scope === "test" ? "还没有演练记录。" : "还没有公开需求。";
      setNotice(notice, items.length ? "" : empty);
    } catch (error) {
      if (version === current && !view.hidden && !workspace.hidden) setNotice(notice, error.message, true);
    }
  }

  function actionForm(item, title, choices, placeholder) {
    const details = el("details");
    const actionForm = el("form");
    const options = el("select");
    options.name = "action";
    for (const [value, text] of choices) {
      const option = el("option", text);
      option.value = value;
      options.append(option);
    }
    const note = field("note", "textarea", true, 600);
    note.placeholder = placeholder;
    const submit = el("button", "保存记录", "secondary");
    submit.type = "submit";
    const status = el("p", "", "notice");
    status.setAttribute("role", "status");
    status.hidden = true;
    actionForm.append(label("处理结果", options), label("沟通凭据或原因", note), submit, status);
    details.append(el("summary", title), actionForm);
    bindForm(actionForm, async (node, values) => {
      await request(`${path}/${encodeURIComponent(item.id)}/actions`, "POST", requestBody(node, values));
      await load();
      setNotice(notice, "已保存沟通记录。");
    });
    return details;
  }

  function renderItem(item) {
    const source = el("a", "查看原帖", "secondary button-link");
    source.href = item.source_url;
    source.target = "_blank";
    source.rel = "noopener noreferrer";
    const approvalLabel = item.state === "ready" ? "尚未发出，重新确认首联" : item.is_test ? "确认演练首联" : "已复核，确认首联";
    const reserve = item.can_reserve ? button(approvalLabel, async (event) => {
      const control = event.currentTarget;
      control.disabled = true;
      try {
        await request(`${path}/${encodeURIComponent(item.id)}/actions`, "POST", requestBody(control, { action: "reserve", rechecked: true }));
        await load();
      } catch (error) {
        setNotice(notice, error.message, true);
      } finally {
        control.disabled = false;
      }
    }, "primary") : null;
    const editable = item.state === "review" ? button("编辑核对结果", () => beginEdit(item)) : null;
    let disposition = null;
    if (item.state === "review" || item.state === "ready") {
      const choices = item.draft ? [["contacted", item.is_test ? "模拟发出" : "已在原帖发出"]] : [];
      choices.push(["declined", "对方拒绝"], ["closed", "需求已结束"]);
      disposition = actionForm(item, "记录进展", choices, "填写原帖回应摘要或结束原因");
    } else if (item.state === "contacted" || item.state === "closed" && item.contacted_at) {
      const choices = [["replied", "收到有效回复"], ["declined", "对方明确拒绝"]];
      if (!item.acknowledgement_note) choices.splice(1, 0, ["acknowledged", "对方仅确认收到"]);
      if (item.state === "contacted") choices.push(["closed", "关闭需求"]);
      disposition = actionForm(item, item.state === "closed" ? "登记迟到的回复" : "登记回复或结束", choices,
        "例如，对方问成片有几张。请省略姓名、电话等个人信息。");
    }
    let status = labels[item.state];
    if (item.state === "ready" && !item.draft) status = "首联已失效，待重新核对";
    if (item.state === "contacted" && item.acknowledgement_note) status = "对方已确认收到";
    if (item.first_appointment_at) status = "曾确认预约";
    const copy = item.draft ? button("复制首联话术", async () => {
      try {
        await navigator.clipboard.writeText(item.draft);
        setNotice(notice, "已复制首联话术。");
      } catch {
        setNotice(notice, "请选中话术文字后复制。", true);
      }
    }) : null;
    const actions = el("div", "", "actions");
    actions.append(source, ...[editable, reserve, copy].filter(Boolean));
    if (item.lead_id) {
      actions.append(button("打开客户咨询", async () => {
        try {
          await openFollowupLead(item.lead_id);
          byID("consult-grid").scrollIntoView({ block: "start" });
          byID("inbox-dialog-name").focus({ preventScroll: true });
        } catch (error) {
          notify(error.message, true);
        }
      }, "primary"));
    }
    const record = el("details", "", "outreach-record");
    record.open = expanded.has(item.id);
    record.addEventListener("toggle", () => {
      if (!record.isConnected) return;
      if (record.open) expanded.add(item.id);
      else expanded.delete(item.id);
    });
    const header = el("summary", "", "outreach-record-header");
    const identity = el("span", "", "outreach-record-identity");
    identity.append(el("strong", item.demand), el("span", item.service));
    const statusClass = item.first_appointment_at || item.state === "replied" ? "positive" :
      item.state === "contacted" || item.state === "review" ? "pending" : "neutral";
    header.append(identity, el("span", status, `outreach-record-status ${statusClass}`));
    const details = el("div", "", "outreach-record-body");
    const date = (value) => value && formatDate(value);
    const fields = [summarize("需求有效期", date(item.valid_until)), summarize("首次联系", date(item.contacted_at)),
      summarize("首次回复", date(item.first_reply_at)), summarize("首次确认预约", date(item.first_appointment_at)),
      ...(item.state === "review" || item.state === "ready" ? item.blockers.map(reason => el("p", reason, "hint")) : []),
      summarize("首联话术", item.draft), summarize("首联记录", item.contact_note), summarize("确认收到", item.acknowledgement_note),
      summarize("处理结果", item.outcome_note), actions, disposition];
    details.append(...fields.filter(Boolean));
    record.append(header, details);
    return record;
  }

  bindForm(form, async (node, values) => {
    const data = {
      source_url: values.source_url, demand: values.demand, service: values.service, next_question: values.next_question,
      valid_until: `${values.valid_until}:00+08:00`,
      invited: node.elements.invited.checked, channel_allows: node.elements.channel_allows.checked,
      service_fits: node.elements.service_fits.checked, is_test: filters.scope === "test"
    };
    await request(editing ? `${path}/${encodeURIComponent(editing)}` : path, editing ? "PUT" : "POST", requestBody(node, data));
    editor.close();
    filters.stage = "";
    filters.offset = 0;
    updateControls();
    await load();
  });
  editor.addEventListener("close", resetEditor);
  byID("outreach-add").addEventListener("click", () => showEditor("录入公开需求"));

  function filter(change) {
    Object.assign(filters, { offset: 0 }, change);
    updateControls();
    load();
  }
  for (const item of scopeButtons) item.addEventListener("click", () => filter({ scope: item.dataset.outreachScope, stage: "" }));
  for (const item of counts) item.addEventListener("click", () => filter({ stage: filters.stage === item.dataset.outreachStage ? "" : item.dataset.outreachStage }));
  period.addEventListener("change", () => filter({}));
  clear.addEventListener("click", () => filter({ stage: "" }));
  previous.addEventListener("click", () => filter({ offset: filters.offset - pageSize }));
  next.addEventListener("click", () => filter({ offset: filters.offset + pageSize }));
  for (const id of ["open-outreach", "go-to-outreach"]) byID(id).addEventListener("click", async () => {
    if (byID("profile-dialog").open) byID("profile-dialog").close();
    await switchView("outreach");
    byID("outreach-heading").focus();
  });
  window.Outreach = { load, reset() {
    ++version;
    if (editor.open) editor.close();
    Object.assign(filters, { scope: "live", stage: "", offset: 0 });
    expanded.clear();
    period.value = "30";
    for (const item of counts) item.querySelector("strong").textContent = "—";
    updateControls();
    list.replaceChildren();
    setNotice(notice);
    resetEditor();
  } };
})();
