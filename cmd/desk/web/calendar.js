"use strict";

(() => {
  const grid = byID("calendar-grid");
  const form = byID("calendar-event-form");
  const notice = byID("calendar-notice");
  const agenda = byID("calendar-agenda");
  const remove = byID("calendar-remove");
  const timezone = "Asia/Shanghai";
  const dateFormatter = new Intl.DateTimeFormat("zh-CN", { timeZone: timezone, month: "long", day: "numeric", weekday: "long" });
  const monthFormatter = new Intl.DateTimeFormat("zh-CN", { timeZone: "UTC", year: "numeric", month: "long" });
  const timeFormatter = new Intl.DateTimeFormat("zh-CN", { timeZone: timezone, hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  let selected = today();
  let month = selected.slice(0, 7);
  let events = [];
  let editing = null;
  let revision = 0;
  let sessionRevision = 0;
  let loadState = "loading";

  function today() {
    return dateKey(new Date());
  }

  function dateKey(value) {
    return localTimeValue(value).slice(0, 10);
  }

  function addDays(date, days) {
    const value = new Date(date + "T00:00:00Z");
    value.setUTCDate(value.getUTCDate() + days);
    return value.toISOString().slice(0, 10);
  }

  function monthRange() {
    const first = month + "-01";
    const weekday = new Date(first + "T00:00:00Z").getUTCDay();
    const previousDays = (weekday + 6) % 7;
    const from = addDays(first, -previousDays);
    const [year, number] = month.split("-").map(Number);
    const daysInMonth = new Date(Date.UTC(year, number, 0)).getUTCDate();
    const count = Math.ceil((previousDays + daysInMonth) / 7) * 7;
    return { from, to: addDays(from, count), count };
  }

  function eventDays(item) {
    const endAt = new Date(Date.parse(item.end_at) - 1);
    return { first: dateKey(item.start_at), last: dateKey(endAt) };
  }

  function eventsInRange(range) {
    const calendarEvents = new Map();
    for (const item of events) {
      const { first, last } = eventDays(item);
      const start = first < range.from ? range.from : first;
      for (let day = start; day <= last && day < range.to; day = addDays(day, 1)) {
        if (!calendarEvents.has(day)) calendarEvents.set(day, []);
        calendarEvents.get(day).push(item);
      }
    }
    return calendarEvents;
  }

  function shortTime(value) {
    return timeFormatter.format(new Date(value));
  }

  function describeTime(item) {
    const { first, last } = eventDays(item);
    if (item.all_day) return first === last ? "全天" : `${first.slice(5)} 至 ${last.slice(5)} · 全天`;
    if (first === last) return `${shortTime(item.start_at)}–${shortTime(item.end_at)}`;
    return `${formatDate(item.start_at)} 至 ${formatDate(item.end_at)}`;
  }

  function agendaItem(item) {
    const row = el("li", "", "calendar-agenda-event");
    row.dataset.kind = item.kind;
    row.append(el("p", describeTime(item), "calendar-event-time"), el("h3", item.title));
    const kind = item.kind === "appointment"
      ? item.status === "completed" ? "客户预约 · 已交付" : "客户预约 · 已确认"
      : item.blocks_time ? "自定日程 · 占用档期" : "自定日程";
    row.append(el("p", kind, "hint"));
    if (item.notes) row.append(el("p", item.notes, "calendar-event-notes"));
    if (item.kind === "manual") row.append(button("编辑日程", () => editEvent(item), "operations-text"));
    if (item.kind === "appointment" && item.lead_id) row.append(button("查看会话", async () => {
      await switchView("leads");
      if (state.view === "leads") window.CustomerInbox?.showConversation(item.lead_id);
    }, "operations-text"));
    return row;
  }

  function render() {
    const currentDay = today();
    const range = monthRange();
    const grouped = eventsInRange(range);
    byID("calendar-month").textContent = monthFormatter.format(new Date(month + "-01T00:00:00Z"));
    const cells = [];
    for (let index = 0; index < range.count; index++) {
      const day = addDays(range.from, index);
      const items = grouped.get(day) || [];
      const cell = el("button", "", "calendar-cell");
      cell.type = "button";
      cell.dataset.date = day;
      cell.dataset.outside = String(!day.startsWith(month));
      cell.setAttribute("aria-pressed", String(day === selected));
      cell.setAttribute("aria-label", `${dateFormatter.format(new Date(day + "T00:00:00+08:00"))}${items.length ? `，${items.length} 项日程` : ""}`);
      cell.tabIndex = day === selected ? 0 : -1;
      if (day === currentDay) cell.setAttribute("aria-current", "date");
      cell.append(el("span", Number(day.slice(-2)), "calendar-date-number"));
      const labels = el("span", "", "calendar-cell-events");
      labels.setAttribute("aria-hidden", "true");
      for (const item of items.slice(0, 2)) {
        const time = item.all_day || dateKey(item.start_at) !== day ? "" : shortTime(item.start_at);
        const label = el("span", "", "calendar-event-tag");
        label.dataset.kind = item.kind;
        if (time) label.append(el("span", time, "calendar-event-tag-time"), document.createTextNode(" "));
        label.append(el("span", item.title, "calendar-event-tag-title"));
        labels.append(label);
      }
      if (items.length > 2) labels.append(el("span", `还有 ${items.length - 2} 项`, "calendar-cell-more"));
      cell.append(labels);
      cell.addEventListener("click", () => selectDay(day, true));
      cells.push(cell);
    }
    grid.replaceChildren(...cells);
    byID("calendar-day").textContent = dateFormatter.format(new Date(selected + "T00:00:00+08:00"));
    const current = grouped.get(selected) || [];
    if (current.length) agenda.replaceChildren(...current.map(agendaItem));
    else {
      const empty = el("li", "", "calendar-agenda-empty");
      empty.append(el("p", { loading: "正在读取日程…", ready: "这一天没有安排。", failed: "暂时无法读取日程。" }[loadState]));
      if (loadState === "ready") empty.append(button("添加日程", () => editEvent(), "operations-text"));
      agenda.replaceChildren(empty);
    }
  }

  async function load() {
    const version = ++revision;
    const range = monthRange();
    loadState = "loading";
    render();
    setNotice(notice);
    try {
      const query = new URLSearchParams({ from: range.from, to: range.to });
      const data = await request("/api/owner/calendar?" + query);
      if (version !== revision) return;
      events = data.events;
      loadState = "ready";
    } catch (error) {
      if (version !== revision) return;
      events = [];
      loadState = "failed";
      setNotice(notice, error.message, true);
    }
    const focused = grid.contains(document.activeElement);
    render();
    if (focused) grid.querySelector('[aria-pressed="true"]')?.focus();
  }

  function selectDay(day, focus = false) {
    selected = day;
    if (!day.startsWith(month)) {
      month = day.slice(0, 7);
      events = [];
      load();
    } else render();
    if (focus) grid.querySelector('[aria-pressed="true"]')?.focus();
  }

  function shiftMonth(by) {
    const [year, number] = month.split("-").map(Number);
    const newMonth = new Date(Date.UTC(year, number - 1 + by, 1));
    const lastDay = new Date(Date.UTC(newMonth.getUTCFullYear(), newMonth.getUTCMonth() + 1, 0)).getUTCDate();
    const day = Math.min(Number(selected.slice(-2)), lastDay);
    selectDay(addDays(newMonth.toISOString().slice(0, 10), day - 1));
  }

  function showAllDayFields() {
    const allDay = form.elements.all_day.checked;
    for (const key of ["start", "end"]) {
      byID(`calendar-${key}-time`).hidden = allDay;
      form.elements[key + "_time"].required = !allDay;
    }
  }

  function editEvent(item = null) {
    editing = item;
    bodyKeys.delete(form);
    form.reset();
    const fields = form.elements;
    const starts = item ? localTimeValue(item.start_at) : selected + "T09:00";
    const ends = item ? localTimeValue(item.end_at) : selected + "T10:00";
    fields.title.value = item?.title || "";
    fields.notes.value = item?.notes || "";
    fields.all_day.checked = Boolean(item?.all_day);
    fields.blocks_time.checked = item ? item.blocks_time : true;
    fields.start_date.value = starts.slice(0, 10);
    fields.end_date.value = item?.all_day ? addDays(ends.slice(0, 10), -1) : ends.slice(0, 10);
    fields.start_time.value = starts.slice(11);
    fields.end_time.value = ends.slice(11);
    byID("calendar-event-heading").textContent = item ? "编辑日程" : "新建日程";
    remove.hidden = !item;
    showAllDayFields();
    openDialog("calendar-event-dialog");
    fields.title.focus();
  }

  byID("calendar-prev").addEventListener("click", () => shiftMonth(-1));
  byID("calendar-next").addEventListener("click", () => shiftMonth(1));
  byID("calendar-today").addEventListener("click", () => selectDay(today()));
  byID("calendar-add").addEventListener("click", () => editEvent());
  grid.addEventListener("keydown", (event) => {
    const delta = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[event.key];
    if (!delta) return;
    event.preventDefault();
    selectDay(addDays(selected, delta), true);
  });
  form.elements.all_day.addEventListener("change", showAllDayFields);
  form.elements.start_date.addEventListener("change", () => {
    if (form.elements.start_date.value > form.elements.end_date.value) {
      form.elements.end_date.value = form.elements.start_date.value;
    }
  });

  bindForm(form, async (_, data) => {
    const item = editing;
    const session = sessionRevision;
    const allDay = Boolean(data.all_day);
    const endDate = allDay ? addDays(data.end_date, 1) : data.end_date;
    const startAt = data.start_date + "T" + (allDay ? "00:00" : data.start_time) + ":00+08:00";
    const endAt = endDate + "T" + (allDay ? "00:00" : data.end_time) + ":00+08:00";
    if (startAt >= endAt) throw new Error("结束时间须晚于开始时间。");
    const payload = requestBody(form, {
      title: data.title.trim(), notes: data.notes.trim(), start_at: startAt, end_at: endAt,
      all_day: allDay, blocks_time: Boolean(data.blocks_time), ...(item ? { revision: item.revision } : {})
    });
    remove.disabled = true;
    try {
      const path = "/api/owner/calendar/events" + (item ? "/" + encodeURIComponent(item.id) : "");
      await request(path, item ? "PUT" : "POST", payload);
      if (session !== sessionRevision) return;
      byID("calendar-event-dialog").close();
      selected = data.start_date;
      if (!selected.startsWith(month)) events = [];
      month = selected.slice(0, 7);
      await load();
    } finally {
      remove.disabled = false;
    }
  });

  remove.addEventListener("click", async () => {
    const item = editing;
    if (!item || !window.confirm(`删除「${item.title}」？`)) return;
    const session = sessionRevision;
    const submit = form.querySelector("button[type=submit]");
    remove.disabled = true;
    submit.disabled = true;
    try {
      await request("/api/owner/calendar/events/" + encodeURIComponent(item.id), "DELETE", requestBody(remove, { revision: item.revision }));
      bodyKeys.delete(remove);
      if (session !== sessionRevision) return;
      byID("calendar-event-dialog").close();
      await load();
    } catch (error) {
      if (session === sessionRevision) setNotice(form.querySelector(".notice"), error.message, true);
    } finally {
      remove.disabled = false;
      submit.disabled = false;
    }
  });

  function openDate(value) {
    const day = dateKey(value);
    if (day) {
      selected = day;
      if (!day.startsWith(month)) events = [];
      month = day.slice(0, 7);
    }
    return switchView("calendar");
  }

  function reset() {
    revision++;
    sessionRevision++;
    selected = today();
    month = selected.slice(0, 7);
    events = [];
    editing = null;
    form.reset();
    grid.replaceChildren();
    agenda.replaceChildren();
    byID("calendar-event-dialog").close();
  }

  window.BusinessCalendar = { load, openDate, reset };
})();
