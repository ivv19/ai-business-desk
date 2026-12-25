"use strict";

(() => {
  const filtersForm = byID("customer-filters");
  const viewForm = byID("customer-view-form");
  const rows = byID("customer-rows");
  const notice = byID("customers-notice");
  const exportButton = byID("customers-export");
  const pageSize = 30;
  const filterKeys = ["q", "appointment", "booking_intent", "rebooking_intent", "status", "source", "priority", "scope"];
  const priorities = { urgent: "紧急", high: "优先", normal: "普通" };
  const appointments = { none: "未预约", scheduled: "已预约", cancelled: "已取消", completed: "已完成" };
  const booking = { requested: "明确想约", undecided: "还在考虑", declined: "明确暂不约", unknown: "暂无依据" };
  const rebooking = { ...booking, requested: "明确想复约" };
  const presets = [
    { id: "all", name: "全部客户", filters: {} },
    { id: "attention", name: "待确认预约", filters: { appointment: "none", booking_intent: "requested" } },
    { id: "repeat", name: "有复约意向", filters: { rebooking_intent: "requested" } }
  ];
  let views = [];
  let activeID = "all";
  let offset = 0;
  let searchTimer;
  let rowsRevision = 0;
  let sessionRevision = 0;

  for (const form of [filtersForm, viewForm]) {
    options(form.elements.status, statusNames, ["new", "qualified", "needs_info", "handoff", "scheduled", "completed", "cancelled", "closed"]);
    options(form.elements.source, sourceNames, leadSources);
    options(form.elements.priority, priorities);
    options(form.elements.appointment, appointments);
    options(form.elements.booking_intent, booking);
    options(form.elements.rebooking_intent, rebooking);
  }

  function filtersFrom(form) {
    return Object.fromEntries(filterKeys.map((key) => [key, form.elements[key].value.trim()]));
  }

  function showFilters(form, filters) {
    for (const key of filterKeys) form.elements[key].value = filters[key] || "";
  }

  function filterQuery() {
    return new URLSearchParams(Object.entries(filtersFrom(filtersForm)).filter(([, value]) => value));
  }

  function stage(item) {
    return statusNames[item.status] || "未记录";
  }

  function channel(item) {
    return sourceNames[item.source] || "未记录";
  }

  function nextAppointment(item) {
    return item.appointment_status === "scheduled" ? item.scheduled_at : "";
  }

  function renderViews() {
    const buttons = [...presets, ...views].map((view) => {
      const node = button(view.name, () => selectView(view), "customer-view-tab");
      node.setAttribute("aria-pressed", String(view.id === activeID));
      return node;
    });
    byID("customer-views").replaceChildren(...buttons);
    byID("customer-remove-view").hidden = !views.some((view) => view.id === activeID);
  }

  async function selectView(view) {
    activeID = view.id;
    showFilters(filtersForm, view.filters);
    const index = [...presets, ...views].indexOf(view);
    const restoreFocus = byID("customer-views").contains(document.activeElement);
    renderViews();
    if (restoreFocus) byID("customer-views").children[index]?.focus();
    await refresh(0);
  }

  function openDetails(item, focusEvidence = false) {
    byID("customer-detail-heading").textContent = item.contact || "未留称呼";
    const inbox = window.CustomerInbox?.describe(item);
    const fields = el("dl", "", "customer-detail-data");
    for (const [label, value] of [
      ["会话", [channel(item), "#" + item.id.slice(-6), item.is_test ? "演练" : ""].filter(Boolean).join(" · ")],
      ["预约状态", appointments[item.appointment_status]], ["业务进度", stage(item)], ["会话情况", inbox?.status],
      ["优先级", inbox?.priority || priorities[item.priority] || "普通"], ["优先处理原因", inbox?.priorityReason],
      ["咨询内容", item.scenario], ["客户目标", item.goal],
      ["负责人", item.owner], ["下次安排", formatDate(nextAppointment(item))], ["最近更新", formatDate(item.updated_at)]
    ]) {
      if (value) fields.append(el("dt", label), el("dd", value));
    }
    const actions = el("div", "", "actions");
    actions.append(button("查看会话", async () => {
      byID("customer-detail-dialog").close();
      await switchView("leads");
      if (state.view === "leads") window.CustomerInbox?.showConversation(item.id);
    }, "primary"));
    if (nextAppointment(item)) actions.append(button("在日历查看", () => {
      byID("customer-detail-dialog").close();
      window.BusinessCalendar?.openDate(item.scheduled_at);
    }));
    const evidence = el("section", "", "customer-insight-evidence");
    const heading = el("h3", "客户原话");
    heading.tabIndex = -1;
    evidence.append(heading);
    for (const [label, value, sources] of [
      ["预约意向", booking[item.booking_intent], [item.booking_intent_evidence]],
      ["客户偏好", item.preferences?.join("、"), item.preference_evidence || []],
      ["沟通偏好", item.communication_preference, [item.communication_preference_evidence]],
      ["复约意向", rebooking[item.rebooking_intent], [item.rebooking_intent_evidence]]
    ]) {
      const title = el("h4", label + " · " + (value || "暂无依据"));
      const group = el("div", "", "customer-evidence-group");
      group.append(title);
      for (const source of sources.filter(Boolean)) {
        const quote = el("blockquote", source.text || "", "preserve");
        const caption = { inquiry: "初次咨询", customer_message: "后来来信", contact_stop: "停止联系记录" }[source.source];
        group.append(quote, el("small", [caption, source.occurred_at ? formatDate(source.occurred_at) : ""].filter(Boolean).join(" · ")));
      }
      evidence.append(group);
    }
    byID("customer-detail-fields").replaceChildren(fields, evidence, actions);
    openDialog("customer-detail-dialog");
    if (focusEvidence) heading.focus();
  }

  function insightCell(item, field, value, hasEvidence, intent) {
    const cell = el("td", "", "customer-insight-cell");
    const text = value || "暂无依据";
    const className = intent ? "customer-insight " + intent : "customer-insight";
    if (!hasEvidence) {
      cell.append(el("span", text, className + (value ? "" : " unknown")));
      return cell;
    }
    const link = button(text, () => openDetails(item, true), className + " customer-evidence-link");
    link.setAttribute("aria-label", field + "：" + text + "，查看客户原话");
    cell.append(link);
    return cell;
  }

  function rowFor(item) {
    const row = el("tr");
    const identity = el("th", "", "customer-row-name");
    identity.scope = "row";
    identity.append(button(item.contact || "未留称呼", () => openDetails(item), "row-link"));
    const shortID = "#" + item.id.slice(-6);
    const metadata = [channel(item), shortID, item.is_test ? "演练" : ""].filter(Boolean).join(" · ");
    identity.append(el("small", metadata, "customer-room-code"));
    const appointment = el("td");
    const appointmentStatus = el("span", appointments[item.appointment_status] || "未记录", "customer-appointment");
    appointmentStatus.dataset.appointment = item.appointment_status;
    appointment.append(appointmentStatus);
    const progress = el("td");
    const inboxStage = { handoff: ["需人工", "handoff"], do_not_contact: ["停止联系", "closed"] }[item.inbox_reason];
    const stageBadge = el("span", inboxStage?.[0] || stage(item), "customer-stage");
    stageBadge.dataset.status = inboxStage?.[1] || item.status;
    progress.append(stageBadge);
    if (item.priority === "urgent" || item.priority === "high") {
      const priority = el("small", priorities[item.priority], "customer-row-priority");
      priority.dataset.priority = item.priority;
      progress.append(priority);
    }
    row.append(identity, appointment,
      insightCell(item, "预约意向", booking[item.booking_intent], item.booking_intent_evidence, item.booking_intent),
      insightCell(item, "客户偏好", item.preferences?.join("、"), item.preference_evidence?.length),
      insightCell(item, "沟通偏好", item.communication_preference, item.communication_preference_evidence),
      insightCell(item, "复约意向", rebooking[item.rebooking_intent], item.rebooking_intent_evidence, item.rebooking_intent),
      el("td", formatDate(nextAppointment(item)) || "—", "operations-datetime"), progress);
    return row;
  }

  function showEmpty(message) {
    const row = el("tr");
    const cell = el("td", message, "empty");
    cell.colSpan = 8;
    row.append(cell);
    rows.replaceChildren(row);
  }

  async function refresh(start = offset) {
    clearTimeout(searchTimer);
    const revision = ++rowsRevision;
    const query = filterQuery();
    byID("customer-clear-filters").hidden = !query.size;
    query.set("limit", pageSize);
    query.set("offset", start);
    setNotice(notice);
    byID("customer-prev").disabled = true;
    byID("customer-next").disabled = true;
    exportButton.disabled = true;
    rows.setAttribute("aria-busy", "true");
    showEmpty("正在整理客户档案…");
    byID("customer-count").textContent = "";
    try {
      const result = await request("/api/owner/customers?" + query);
      if (revision !== rowsRevision) return;
      if (start > 0 && !result.items.length) return refresh(0);
      offset = start;
      if (result.items.length) rows.replaceChildren(...result.items.map(rowFor));
      else showEmpty("没有符合这些条件的客户。");
      byID("customer-count").textContent = result.total
        ? `${start + 1}–${start + result.items.length} 条，共 ${result.total} 条`
        : "0 条客户记录";
      byID("customer-prev").disabled = start === 0;
      byID("customer-next").disabled = start + result.items.length >= result.total;
      exportButton.disabled = result.total === 0;
    } catch (error) {
      if (revision === rowsRevision) {
        showEmpty("未能读取客户档案。");
        byID("customer-count").textContent = "";
        setNotice(notice, error.message, true);
      }
    } finally {
      if (revision === rowsRevision) rows.removeAttribute("aria-busy");
    }
  }

  async function load() {
    const revision = sessionRevision;
    const viewRefresh = request("/api/owner/customer-views");
    const results = await Promise.allSettled([viewRefresh, refresh()]);
    if (revision !== sessionRevision) return;
    if (results[0].status === "fulfilled") {
      views = results[0].value.items;
      if (!presets.some((view) => view.id === activeID) && !views.some((view) => view.id === activeID)) await selectView(presets[0]);
    } else if (notice.hidden) setNotice(notice, "暂时无法读取已保存的表格。", true);
    renderViews();
  }

  filtersForm.addEventListener("submit", (event) => { event.preventDefault(); refresh(0); });
  filtersForm.addEventListener("input", (event) => {
    rowsRevision++;
    clearTimeout(searchTimer);
    byID("customer-prev").disabled = true;
    byID("customer-next").disabled = true;
    exportButton.disabled = true;
    showEmpty("正在筛选客户…");
    byID("customer-count").textContent = "";
    searchTimer = setTimeout(() => refresh(0), event.target.name === "q" ? 200 : 0);
  });
  byID("customer-clear-filters").addEventListener("click", () => selectView(presets[0]));
  byID("customer-prev").addEventListener("click", () => refresh(offset - pageSize));
  byID("customer-next").addEventListener("click", () => refresh(offset + pageSize));
  byID("customer-view-new").addEventListener("click", () => {
    viewForm.reset();
    bodyKeys.delete(viewForm);
    showFilters(viewForm, filtersFrom(filtersForm));
    openDialog("customer-view-dialog");
    viewForm.elements.name.focus();
  });
  bindForm(viewForm, async (form, values) => {
    const revision = sessionRevision;
    const view = await request("/api/owner/customer-views", "POST", requestBody(form, {
      name: values.name.trim(), filters: filtersFrom(form)
    }));
    if (revision !== sessionRevision) return;
    views = views.filter((item) => item.id !== view.id).concat(view);
    byID("customer-view-dialog").close();
    await selectView(view);
  });

  byID("customer-remove-view").addEventListener("click", async (event) => {
    const target = views.find((view) => view.id === activeID);
    if (!target || !window.confirm(`移除「${target.name}」表格？客户档案会保留。`)) return;
    const trigger = event.currentTarget;
    const revision = sessionRevision;
    trigger.disabled = true;
    try {
      await request("/api/owner/customer-views/" + encodeURIComponent(target.id), "DELETE");
      if (revision !== sessionRevision) return;
      views = views.filter((view) => view.id !== target.id);
      if (activeID === target.id) await selectView(presets[0]);
      else renderViews();
    } catch (error) {
      if (revision === sessionRevision) setNotice(notice, error.message, true);
    } finally {
      trigger.disabled = false;
    }
  });

  exportButton.addEventListener("click", async () => {
    const revision = rowsRevision;
    exportButton.disabled = true;
    setNotice(notice);
    try {
      const response = await fetch("/api/owner/customers.xlsx?" + filterQuery(), { cache: "no-store" });
      if (revision !== rowsRevision) return;
      if (response.status === 401) {
        loginScreen();
        setNotice(byID("login-error"), "登录已失效，请重新登录。", true);
        return;
      }
      if (!response.ok) {
        const failure = await response.json().catch(() => null);
        throw new Error(failure?.error || "暂时无法导出 Excel。");
      }
      const file = await response.blob();
      if (revision !== rowsRevision) return;
      const url = URL.createObjectURL(file);
      const link = el("a");
      link.href = url;
      const viewName = [...presets, ...views].find((view) => view.id === activeID)?.name || "客户档案";
      link.download = viewName.replace(/[<>:"/\\|?*]/g, "-") + ".xlsx";
      document.body.append(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1500);
    } catch (error) {
      if (revision === rowsRevision) setNotice(notice, error.message, true);
    } finally {
      if (revision === rowsRevision) exportButton.disabled = false;
    }
  });

  function reset() {
    rowsRevision++;
    sessionRevision++;
    clearTimeout(searchTimer);
    activeID = "all";
    offset = 0;
    views = [];
    filtersForm.reset();
    viewForm.reset();
    rows.replaceChildren();
    byID("customer-detail-fields").replaceChildren();
    for (const id of ["customer-detail-dialog", "customer-view-dialog"]) byID(id).close();
    renderViews();
  }

  renderViews();
  window.CustomerDirectory = { load, reset };
})();
