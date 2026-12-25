"use strict";

const personalDialog = byID("profile-dialog");
const personalForm = byID("profile-form");
const personalResult = byID("profile-result");
const personalStatus = byID("profile-status");
const personalHeading = byID("profile-heading");
const personalRun = byID("profile-run");
const personalAdjust = byID("profile-adjust");
const personalKnowledge = byID("profile-knowledge");
const scenePresets = {
  photography: {
    label: "摄影摄像", topic: "第一次外景约拍，提前准备这三件事", audience: "第一次拍外景写真的朋友",
    situation: "第一次拍外景，不确定穿哪套衣服、到哪里集合，遇到下雨又怕白跑一趟。",
    focus: "出发前把风格、穿搭和集合点确定下来。",
    advice: "先挑两张喜欢的参考照，再准备一套主穿搭和一套备用。出发前和摄影师确认集合点和下雨方案。",
    action: "打算拍哪种风格？发我一张参考照，我们可以先聊穿搭和地点。",
    questions: ["拍完会给原片吗？改期要提前多久？", "拍摄怎么收费？有没有套餐？", "周六下午能约拍吗？"]
  },
  creative: {
    label: "设计剪辑与创意接单", topic: "找人剪视频前，先准备好这些素材", audience: "第一次找人剪视频的客户",
    situation: "手里有一堆视频和图片，发给剪辑师之前不知道该挑哪些。",
    focus: "先确认成片发到哪里，横屏和竖屏需要的画面不一样。",
    advice: "把原始视频、参考链接和必须出现的文字分开整理。圈出一段最喜欢的参考，说明你喜欢什么。",
    action: "发一条你喜欢的视频，再说说成片准备发在哪儿。",
    questions: ["做一条视频需要准备哪些素材？", "可以改几次，多久能交付？"]
  },
  retail: {
    label: "零售与电商", topic: "两款都喜欢，怎么选更适合自己的那款", audience: "正在比较款式的买家",
    situation: "两款看起来差不多，买回来才发现尺寸或用法和想象中不一样。",
    focus: "先把自己的使用条件写下来，再去对比商品介绍。",
    advice: "先看最常用的场景，再量一下实际要放的位置。下单前找商家把两款具体尺寸和用法对一遍。",
    action: "把在比较的两个款式发来，说一下打算怎么用。",
    questions: ["有现货吗，什么时候可以发货？", "不同款式有什么区别？"]
  },
  local_service: {
    label: "门店与到家服务", topic: "约服务前，先把时间和地点说清楚", audience: "第一次预约到店或上门服务的客户",
    situation: "到了预约当天，才发现定位不清楚，或双方对服务范围理解不同。",
    focus: "把约定的项目、时间和地点留在同一条确认消息里。",
    advice: "预约时确认具体项目和时间，再问清到店地址或上门范围。如果需要预留停车或进门时间，也提前说一声。",
    action: "说一下你想办什么、希望哪天，我帮你核对预约需要的信息。",
    questions: ["可以预约周六下午吗？", "到店或上门之前需要准备什么？"]
  },
  professional: {
    label: "咨询与专业服务", topic: "第一次来咨询，怎么把问题说清楚", audience: "第一次约咨询的客户",
    situation: "攒了好几个问题，但只有一次咨询时间，不知道从哪件说起。",
    focus: "先想好这次咨询结束时，你最想带走哪个结论。",
    advice: "先挑一件做完就能继续往下走的事。说一下已经试过什么，再带上一份最能说明现状的资料。",
    action: "准备约咨询的话，可以先说说眼下最卡的一步。",
    questions: ["第一次咨询可以解决什么问题？", "咨询前要准备哪些资料？"]
  },
  education: {
    label: "课程与教培", topic: "零基础怎么判断一门课适不适合自己", audience: "正在选课的零基础学员",
    situation: "课名看着都差不多，真正上课才发现节奏或难度不合适。",
    focus: "用第一节课的练习任务判断难度，比只看课程名字更直观。",
    advice: "先看第一课要掌握什么、每周要投入多久。能试听的话，留意老师会不会讲清例题和练习。",
    action: "告诉我你现在学到哪一步，我可以帮你看该先了解哪部分。",
    questions: ["这门课适合零基础吗？", "可以先了解课程内容和上课时间吗？"]
  },
  business_service: {
    label: "企业与商家服务", topic: "团队忙不过来时，先省掉哪件重复的事", audience: "每天要处理重复事务的小团队",
    situation: "团队反复回复相同的咨询，还要自己抄到表格里，一忙就容易漏。",
    focus: "从每天耗时最长、又有固定步骤的事项开始。",
    advice: "先记下一周里重复最多的三件事。挑一件步骤固定的做试点，把处理前后的时间和漏单情况记下来。",
    action: "如果你也有一件每天都在重复的工作，可以先说说现在怎么做。",
    questions: ["你能帮小团队解决哪类问题？", "合作前需要我们提供什么？"]
  },
  other: {
    label: "其他业务", topic: "第一次下单前，可以先确认哪三件事", audience: "第一次了解这项服务的客户",
    situation: "想下单但还没弄清服务会做什么、需要等多久，以及下一步找谁。",
    focus: "先把交付内容、准备材料和联系方式问清楚。",
    advice: "先问清服务包含哪些内容，再确认你需要准备什么。最后约定下一次联系的时间和方式。",
    action: "如果你有具体需求，可以先用一句话说一下想办什么。",
    questions: ["可以介绍一下你的服务吗？", "我想了解流程和费用。"]
  }
};
const personalPlatforms = {
  undecided: "先在工作台体验", douyin: "抖音", xiaohongshu: "小红书", wechat_video: "视频号",
  wechat: "微信", qq: "QQ", web: "我的服务页"
};
const goalChannels = {
  content: ["undecided", "douyin", "xiaohongshu", "wechat_video", "wechat", "qq"],
  reply: ["undecided", "wechat", "web", "douyin", "xiaohongshu", "qq"],
  acquisition: ["undecided", "wechat", "web", "douyin", "xiaohongshu", "wechat_video", "qq"]
};
const goalEstimates = {
  content: "现在可做初稿，审核后再安排发布",
  reply: "现在可看回复样例，缺资料时会提示",
  acquisition: "现在可试话术和检查已有咨询"
};
const personalTaskHeadings = { reply: "先回一条客户消息", content: "先做一份内容草稿", acquisition: "先写一句怎么开口" };
const personalSteps = {
  info: { title: "个人信息", description: "助手会根据业务场景为你挑选示例。" },
  pick: { number: "第 1 步，共 3 步", title: "想让助手先做哪一件？" },
  task: { number: "第 2 步，共 3 步" },
  result: { number: "第 3 步，共 3 步", title: "看看助手做得怎么样" }
};
const customerLabels = {
  individual: "个人客户", family: "家庭或亲子", small_business: "个体商户或工作室",
  company: "企业团队", local: "同城客户", existing: "已咨询或回访客户"
};
let personalRecords = [];
let personalRevision = 0;
let personalUploads = false;
let personalAction = false;
let personalChoicesVersion = 0;
let personalStep = "pick";
let savedPersonalProfile;
let personalTrialChannels = {};

function personalChoices(container, name, choices) {
  for (const [value, labelText] of Object.entries(choices)) {
    const input = field(name, "checkbox");
    input.value = value;
    const control = el("label", "", "check");
    control.append(input, el("span", labelText));
    container.append(control);
  }
}

personalChoices(byID("profile-scene-options"), "scenes",
  Object.fromEntries(Object.entries(scenePresets).map(([value, item]) => [value, item.label])));
personalChoices(byID("profile-customer-options"), "customer_types", customerLabels);

function checkedPersonal(name) {
  return new FormData(personalForm).getAll(name);
}

function activeScene() {
  return scenePresets[personalForm.elements.trial_scene.value] || scenePresets.other;
}

function activeReplyQuestion() {
  const { sample_question, custom_question } = personalForm.elements;
  return sample_question.value === "custom" ? custom_question.value.trim() : sample_question.value;
}

function contentChannel(channel, format) {
  if (channel !== "undecided") return channel;
  return format === "video" ? "douyin" : "xiaohongshu";
}

function summarizePersonalTask() {
  const { goal, channel, content_format } = personalForm.elements;
  const summary = byID("profile-task-summary");
  summary.hidden = goal.value === "reply";
  switch (goal.value) {
    case "reply":
      summary.textContent = activeReplyQuestion() || "粘贴一句客户原话，助手会先帮你起草。";
      personalRun.textContent = "生成回复样例";
      break;
    case "content":
      summary.textContent = content_format.value === "video" ?
        "先做「" + activeScene().topic + "」，适合发到" + personalPlatforms[contentChannel(channel.value, content_format.value)] + "。" :
        "选你自己的照片或先用示例，再挑样式，看看封面和内页。";
      personalRun.textContent = content_format.value === "video" ? "生成短视频草稿" : "开始做图文";
      break;
    case "acquisition": {
      const audience = checkedPersonal("customer_types").map((key) => customerLabels[key]).join("、") || "个人客户";
      summary.textContent = "先为「" + audience + "」写一句合适的开场白。";
      personalRun.textContent = "试写开场白";
      break;
    }
  }
}

function showPersonalStep(step, focus = true) {
  personalStep = step;
  personalChoicesVersion++;
  for (const key of Object.keys(personalSteps)) byID("profile-step-" + key).hidden = key !== step;
  const { title, number, description } = personalSteps[step];
  const stepLabel = byID("profile-step-label");
  stepLabel.textContent = number || "";
  stepLabel.hidden = !number;
  personalHeading.textContent = title || personalTaskHeadings[personalForm.elements.goal.value];
  const lead = byID("profile-description");
  lead.textContent = description || "";
  lead.hidden = !description;
  setNotice(personalStatus);
  if (step === "task") summarizePersonalTask();
  personalDialog.scrollTop = 0;
  if (focus) personalHeading.focus({ preventScroll: true });
}

function refreshPersonalOptions(channel = personalForm.elements.channel.value, primaryScene = personalForm.elements.trial_scene.value) {
  const { elements } = personalForm;
  const scenes = checkedPersonal("scenes");
  const customers = checkedPersonal("customer_types");
  byID("profile-scenes-label").textContent = scenes.length ?
    scenes.map((key) => scenePresets[key].label).join("、") : "选择业务场景（可多选）";
  byID("profile-customers-label").textContent = customers.length ?
    customers.map((key) => customerLabels[key]).join("、") : "选择客户类型（可多选）";
  elements.trial_scene.replaceChildren();
  options(elements.trial_scene, Object.fromEntries(scenes.map((key) => [key, scenePresets[key].label])), scenes);
  elements.trial_scene.value = scenes.includes(primaryScene) ? primaryScene : scenes[0] || "";
  const goal = elements.goal.value;
  byID("profile-trial-scene").hidden = !goal || scenes.length < 2;
  byID("profile-platform").hidden = goal !== "content";
  personalKnowledge.hidden = goal !== "reply";
  const channels = goalChannels[goal] || ["undecided"];
  elements.channel.replaceChildren();
  options(elements.channel, personalPlatforms, channels);
  elements.channel.value = channels.includes(channel) ? channel : "undecided";
  byID("profile-estimate").textContent = goalEstimates[goal] || "选好任务后自动显示";
  for (const branch of Object.keys(goalChannels)) byID("profile-" + branch).hidden = branch !== goal;

  const question = elements.sample_question.value;
  const samples = activeScene().questions;
  elements.sample_question.replaceChildren();
  for (const text of samples) {
    const choice = el("option", text);
    choice.value = text;
    elements.sample_question.append(choice);
  }
  const custom = el("option", "换成我的客户问题");
  custom.value = "custom";
  elements.sample_question.append(custom);
  elements.sample_question.value = samples.includes(question) || question === "custom" ? question : samples[0];
  const ownQuestion = elements.sample_question.value === "custom";
  byID("profile-question").hidden = goal !== "reply";
  byID("profile-sample-question").hidden = ownQuestion;
  byID("profile-custom-question").hidden = !ownQuestion;
  byID("profile-change-question").textContent = ownQuestion ? "改用行业示例" : "填写自己的问题";
  if (personalStep === "task") summarizePersonalTask();
}

function fillPersonalProfile(data) {
  personalForm.reset();
  for (const name of ["name", "contact", "scene_notes", "goal", "reply_style", "acquisition_style"]) {
    if (data?.[name]) personalForm.elements[name].value = data[name];
  }
  if (!data?.name) {
    personalForm.elements.name.value = setupData.identity?.display_name || "";
    const { scene, note } = setupBusinessFields(setupData.identity?.business || "");
    personalForm.elements.scene_notes.value = note;
    personalForm.querySelector(`[name=scenes][value=${scene || "other"}]`).checked = true;
  }
  for (const name of ["scenes", "customer_types"]) {
    for (const input of personalForm.querySelectorAll(`[name=${name}]`)) {
      if (data?.[name]?.includes(input.value)) input.checked = true;
    }
  }
  byID("profile-scenes").open = false;
  byID("profile-customers").open = false;
  byID("profile-notes").open = Boolean(personalForm.elements.scene_notes.value);
  refreshPersonalOptions(data?.channel, data?.scenes?.[0]);
}

function personalPayload() {
  const data = formValues(personalForm);
  const scenes = checkedPersonal("scenes");
  for (const field of ["name", "contact", "scene_notes"]) data[field] = data[field].trim();
  return {
    ...Object.fromEntries(["name", "contact", "scene_notes", "goal", "channel", "reply_style", "acquisition_style"]
      .map((key) => [key, data[key]])),
    scenes: data.trial_scene ? [data.trial_scene, ...scenes.filter((key) => key !== data.trial_scene)] : scenes,
    customer_types: checkedPersonal("customer_types")
  };
}

function showPersonalResult(title, body, foot = []) {
  const actions = el("div", "", "actions profile-result-actions");
  actions.append(...foot);
  personalResult.replaceChildren(el("h3", title), ...body, actions);
  personalResult.hidden = false;
  showPersonalStep("result");
}

function showPersonalFiles(openID) {
  const shown = personalRecords.slice(0, 4);
  const items = [];
  for (const record of shown) {
    const row = el("details");
    row.open = record.id === openID;
    const publicUse = record.visibility === "public";
    const status = record.status === "published" ? (publicUse ? "已发布 · 可用于回复" : "已入库 · 仅自己可见") :
      record.status === "draft" ? "待核对" : "旧版本";
    row.append(el("summary", record.filename + " · " + status));
    for (const fact of record.facts || []) {
      row.append(el("p", [fact.title, fact.text, knowledgeLocation(fact)].filter(Boolean).join(" · "), "preserve"));
    }
    for (const issue of record.issues || []) {
      row.append(el("p", [knowledgeLocation(issue), issue.message].filter(Boolean).join(" · "), "hint"));
    }
    if (record.status === "draft" && !record.issues?.length && record.facts?.length) {
      row.append(button(publicUse ? "确认用于客户回复" : "确认收入知识库", async (event) => {
        const control = event.currentTarget;
        control.disabled = true;
        try {
          await request("/api/owner/knowledge/" + encodeURIComponent(record.id) + "/publish", "POST", {});
          await fetchPersonalFiles(record.id);
          setNotice(byID("profile-upload-status"), "资料已确认。");
        } catch (err) {
          setNotice(byID("profile-upload-status"), err.message, true);
        } finally {
          control.disabled = false;
        }
      }));
    }
    items.push(row);
  }
  if (personalRecords.length > shown.length) {
    items.push(button("查看全部知识资料", async () => {
      personalDialog.close();
      await switchView("knowledge");
    }, "row-link"));
  }
  byID("profile-file-list").replaceChildren(...items);
}

async function fetchPersonalFiles(openID) {
  const revision = personalRevision;
  const records = await request("/api/owner/knowledge");
  if (!personalDialog.open || revision !== personalRevision) return;
  personalRecords = records;
  showPersonalFiles(openID);
}

async function uploadPersonalFiles(files) {
  if (!files.length) return;
  const status = byID("profile-upload-status");
  if (personalUploads) {
    setNotice(status, "资料上传中，请等这批完成后再添加。");
    return;
  }
  personalUploads = true;
  const revision = personalRevision;
  const visibility = personalForm.elements.share_files.checked ? "public" : "internal";
  const failures = [];
  let count = 0;
  let latest = "";
  try {
    for (const item of files) {
      if (!personalDialog.open || revision !== personalRevision) break;
      setNotice(status, "正在读取 " + item.name);
      const data = new FormData();
      data.set("file", item);
      data.set("visibility", visibility);
      try {
        const result = await request("/api/owner/knowledge/upload", "POST", data);
        latest = result.id;
        count++;
      } catch (err) {
        failures.push(item.name + " · " + err.message);
      }
    }
    if (!personalDialog.open || revision !== personalRevision) return;
    if (count) await fetchPersonalFiles(latest);
    setNotice(status, [count ? `已上传 ${count} 份资料，请先核对条目。` : "", ...failures].filter(Boolean).join("\n"), failures.length > 0);
  } catch (err) {
    if (personalDialog.open && revision === personalRevision) setNotice(status, err.message, true);
  } finally {
    personalUploads = false;
  }
}

function copyPersonalText(label, text, style = "primary") {
  return button(label, () => navigator.clipboard.writeText(text)
    .then(() => setNotice(personalStatus, "已复制。"))
    .catch(() => setNotice(personalStatus, "请选中这段文字后复制。", true)), style);
}

function openPersonalKnowledge() {
  showPersonalStep("task", false);
  personalKnowledge.open = true;
  personalKnowledge.querySelector("summary").focus();
}

async function previewPersonalReply(data) {
  const question = activeReplyQuestion();
  if (!question) {
    personalForm.elements.custom_question.focus();
    throw new Error("请粘贴一句客户的问题，或选择一个样例。");
  }
  const result = await request("/api/owner/experience/reply", "POST", {
    question, style: data.reply_style, scene: data.scenes[0] || "other"
  });
  return () => {
    if (result.status === "no_reply") {
      showPersonalResult("客户已要求停止联系", [el("p", result.explanation, "hint")], []);
      return;
    }
    const details = [el("p", "客户问 · " + question, "hint"), el("p", result.reply, "preserve"), el("p", result.explanation, "hint")];
    if (result.references?.length) {
      const references = el("details", "", "profile-result-detail");
      references.append(el("summary", "查看引用资料（" + result.references.length + " 条）"));
      for (const source of result.references) {
        references.append(el("p", [source.filename, source.title, knowledgeLocation(source),
          source.version && "版本 " + source.version].filter(Boolean).join(" · "), "hint"));
      }
      details.push(references);
    }
    const needsReview = result.status === "handoff" || result.status === "conflict";
    const revision = personalRevision;
    const rehearse = rehearsalButton(question, {
      isCurrent: () => personalDialog.open && personalRevision === revision &&
        personalStep === "result" && personalResult.contains(rehearse),
      feedback: personalStatus,
      open: () => personalDialog.close()
    });
    const actions = [rehearse];
    if (!needsReview) actions.push(copyPersonalText("复制这条回复", result.reply, "secondary"));
    if (!["grounded", "suggestion"].includes(result.status)) actions.push(button("补充或核对业务资料", openPersonalKnowledge));
    details.push(el("p", "演练咨询会标为测试。", "hint"));
    showPersonalResult(needsReview ? "这条咨询需要核对" : "这条回复可以先这样写", details, actions);
  };
}

function personalContentBrief(data, format) {
  const preset = activeScene();
  const chosen = contentChannel(data.channel, format);
  return {
    channel: chosen, format, title: preset.topic, topic: preset.focus,
    audience: preset.audience, customer_profile: preset.audience,
    scene: (data.scene_notes || preset.situation).slice(0, 240), proof: preset.advice, cta: preset.action
  };
}

async function viewPersonalContent(id) {
  personalDialog.close();
  await switchView("content");
  if (id) await loadContent(id);
}

async function generatePersonalContent(data, format) {
  const record = await request("/api/owner/content", "POST", personalContentBrief(data, format));
  const chapters = record.copy.split("\n\n");
  const preview = el("details", "", "profile-result-detail");
  preview.append(el("summary", "展开完整草稿"), el("p", record.copy, "preserve"));
  return () => showPersonalResult(format === "graphic" ? "图文草稿已生成" : "短视频草稿已生成", [
    el("p", personalPlatforms[record.channel] + " · " + record.title, "hint"),
    el("p", chapters[1] || chapters[0], "preserve"), preview
  ], [button("打开草稿并审核", () => viewPersonalContent(record.id).catch((err) => notify(err.message, true)), "primary")]);
}

function openingSuggestion(data) {
  const target = data.customer_types.map((key) => customerLabels[key]).join("、") || "个人客户";
  const scene = activeScene();
  const photographyPrompts = {
    family: "这次想给孩子拍一组，还是想拍全家一起的照片？",
    local: "你大概在哪一带，想拍外景还是室内？"
  };
  const relevantPrompt = data.scenes[0] === "photography" && data.customer_types.map((key) => photographyPrompts[key]).find(Boolean);
  const customerQuestion = data.customer_types.includes("company") || data.customer_types.includes("small_business") ?
    "方便说说你们现在最想解决哪一步吗？" : "你现在最想先了解哪一部分？";
  const draft = {
    consultative: "你好，" + (relevantPrompt || customerQuestion),
    case_example: "你好，可以先给你一个参考做法。" + scene.advice + (relevantPrompt || "你目前准备到哪一步了？"),
    direct: "你好，我这边做" + scene.label + "。" + (relevantPrompt || "你想先了解流程，还是直接聊你的需求？")
  }[data.acquisition_style];
  return () => showPersonalResult("开场白样例", [
    el("p", "面向 " + target, "hint"),
    el("p", draft, "preserve")
  ], [copyPersonalText("复制开场白", draft), button("检查已有咨询", (event) => runPersonalAction("followup", event.currentTarget))]);
}

async function checkPersonalFollowups(data) {
  const result = await request("/api/owner/followups/scan", "POST", requestBody(personalForm, { style: data.acquisition_style }));
  return () => {
    bodyKeys.delete(personalForm);
    const items = result.items || [];
    const show = items.slice(0, 3).map((item) => block(item.contact || "一条客户咨询", [
      el("p", item.reason === "callback_due" ? "约定的回访时间已到" : "已发报价，仍等客户回复", "hint"),
      el("p", item.draft, "preserve"),
      button("打开这条咨询", async () => {
        personalDialog.close();
        await switchView("leads");
        byID("customer-operations").open = true;
        await openFollowupLead(item.lead_id);
      })
    ]));
    if (!show.length) {
      showPersonalResult("现在没有需要跟进的咨询", [
        el("p", "助手检查了到期回访和已发出报价的咨询。有新的客户消息时，可以从工作台录入。", "hint")
      ], [button("录入客户咨询", () => {
        personalDialog.close();
        byID("open-lead-form").click();
      }, "primary")]);
      return;
    }
    showPersonalResult("待跟进客户", show, [button("查看全部跟进建议", async () => {
      personalDialog.close();
      await switchView("leads");
      byID("customer-operations").open = true;
      byID("followup-panel").open = true;
      byID("followup-panel").scrollIntoView({ block: "nearest" });
    }, "primary")]);
  };
}

const personalActions = {
  reply: previewPersonalReply,
  graphic: (data) => generatePersonalContent(data, "graphic"),
  video: (data) => generatePersonalContent(data, "video"),
  opening: openingSuggestion,
  followup: checkPersonalFollowups,
  analyze: (data) => () => {
    const topic = activeScene().topic;
    viewPersonalContent().then(async () => {
      const form = byID("content-analysis-form");
      const panel = byID("content-analysis-panel");
      if (!form.elements.title.value) form.elements.title.value = "参考 · " + topic;
      panel.open = true;
      panel.scrollIntoView({ block: "start" });
      if (data.channel !== "undecided") notify("已选择 " + personalPlatforms[data.channel] + "。可添加你有权使用的参考内容。");
      form.elements.source_url.focus();
    }).catch((err) => notify(err.message, true));
  }
};

let openingPersonalDialog = false;

async function openPersonalDialog(step, control) {
  if (openingPersonalDialog || personalDialog.open) return;
  openingPersonalDialog = true;
  control.disabled = true;
  try {
    const { profile } = await request("/api/owner/profile").catch((error) => {
      if (step === "info" || error.status === 401) throw error;
      return {};
    });
    savedPersonalProfile = profile;
    personalTrialChannels = profile?.goal ? { [profile.goal]: profile.channel } : {};
    fillPersonalProfile(savedPersonalProfile);
    personalAdjust.open = false;
    personalKnowledge.open = false;
    setNotice(byID("profile-upload-status"));
    setNotice(byID("profile-preference-status"));
    showPersonalStep(step, false);
    personalDialog.showModal();
    personalHeading.focus({ preventScroll: true });
  } catch (error) {
    if (error.status !== 401) notify(error.message, true);
  } finally {
    openingPersonalDialog = false;
    control.disabled = false;
  }
}

byID("open-profile").addEventListener("click", (event) => openPersonalDialog("info", event.currentTarget));
byID("open-assistant").addEventListener("click", (event) => openPersonalDialog("pick", event.currentTarget));
byID("profile-change-question").addEventListener("click", () => {
  personalChoicesVersion++;
  const { sample_question, custom_question } = personalForm.elements;
  const showOwn = sample_question.value !== "custom";
  sample_question.value = showOwn ? "custom" : activeScene().questions[0];
  refreshPersonalOptions();
  (showOwn ? custom_question : sample_question).focus();
});

for (const control of personalForm.querySelectorAll("[data-profile-goal]")) {
  control.addEventListener("click", () => {
    const goal = control.dataset.profileGoal;
    personalForm.elements.goal.value = goal;
    refreshPersonalOptions(personalTrialChannels[goal] || "undecided");
    personalAdjust.open = false;
    personalKnowledge.open = false;
    setNotice(byID("profile-preference-status"));
    showPersonalStep("task");
  });
}

for (const control of personalForm.querySelectorAll("[data-profile-nav]")) {
  control.addEventListener("click", () => showPersonalStep(control.dataset.profileNav));
}

personalKnowledge.addEventListener("toggle", () => {
  if (!personalKnowledge.open || personalStep !== "task" || !personalDialog.open) return;
  const revision = personalRevision;
  fetchPersonalFiles().catch((error) => {
    if (personalDialog.open && revision === personalRevision) setNotice(byID("profile-upload-status"), error.message, true);
  });
});

personalDialog.addEventListener("close", () => {
  personalRevision++;
  personalResult.hidden = true;
  personalResult.replaceChildren();
  byID("profile-file-list").replaceChildren();
});

personalForm.addEventListener("change", (event) => {
  const name = event.target.name;
  const { channel, goal } = personalForm.elements;
  if (name === "channel") personalTrialChannels[goal.value] = channel.value;
  if (["scenes", "customer_types", "trial_scene", "sample_question"].includes(name)) refreshPersonalOptions();
  if (personalStep === "task" && ["channel", "content_format"].includes(name)) summarizePersonalTask();
});
personalForm.addEventListener("input", (event) => {
  if (!["share_files", ""].includes(event.target.name)) personalChoicesVersion++;
  if (event.target.name === "custom_question") summarizePersonalTask();
});

personalForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  if (personalStep !== "info") return;
  setNotice(personalStatus);
  const { name, contact, scene_notes, scenes } = personalPayload();
  if (!scenes.length) {
    byID("profile-scenes").open = true;
    byID("profile-scenes").querySelector("input").focus();
    setNotice(personalStatus, "先选一个与你有关的业务场景。", true);
    return;
  }
  const control = byID("profile-save");
  const revision = personalRevision;
  if (control.disabled) return;
  control.disabled = true;
  try {
    const old = savedPersonalProfile;
    const { profile } = await request("/api/owner/profile", "PUT", {
      name, contact, scene_notes, scenes, goal: old?.goal || "", channel: old?.channel || "undecided",
      reply_style: old?.reply_style || "", acquisition_style: old?.acquisition_style || "", customer_types: old?.customer_types || []
    });
    if (personalDialog.open && revision === personalRevision) {
      savedPersonalProfile = profile;
      setNotice(personalStatus, "个人信息已保存。");
    }
  } catch (error) {
    if (personalDialog.open && revision === personalRevision) setNotice(personalStatus, error.message, true);
  } finally {
    control.disabled = false;
  }
});

byID("profile-save-preferences").addEventListener("click", async (event) => {
  const control = event.currentTarget;
  const status = byID("profile-preference-status");
  const revision = personalRevision;
  const choices = personalChoicesVersion;
  control.disabled = true;
  try {
    const data = personalPayload();
    const { profile } = await request("/api/owner/profile", "PUT", data);
    if (personalDialog.open && revision === personalRevision) {
      savedPersonalProfile = profile;
      if (choices === personalChoicesVersion) setNotice(status, "偏好已保存。");
    }
  } catch (error) {
    if (personalDialog.open && revision === personalRevision && choices === personalChoicesVersion) setNotice(status, error.message, true);
  } finally {
    control.disabled = false;
  }
});

async function runPersonalAction(action, control) {
  if (personalAction) return;
  setNotice(personalStatus);
  const revision = personalRevision;
  const choices = personalChoicesVersion;
  personalAction = true;
  control.disabled = true;
  control.setAttribute("aria-busy", "true");
  try {
    const render = await personalActions[action](personalPayload());
    if (personalDialog.open && revision === personalRevision && choices === personalChoicesVersion) render();
  } catch (error) {
    if (personalDialog.open && revision === personalRevision && choices === personalChoicesVersion) setNotice(personalStatus, error.message, true);
  } finally {
    personalAction = false;
    control.disabled = false;
    control.removeAttribute("aria-busy");
  }
}

personalRun.addEventListener("click", () => {
  const { goal, content_format } = personalForm.elements;
  if (goal.value === "content" && content_format.value === "graphic") {
    const brief = personalForm.elements.scene_notes.value.trim() || activeScene().topic;
    personalDialog.close();
    window.openGraphicStudio(brief);
    return;
  }
  const action = { reply: "reply", content: content_format.value, acquisition: "opening" }[goal.value];
  if (action) runPersonalAction(action, personalRun);
});

for (const control of personalForm.querySelectorAll("[data-profile-action]")) {
  control.addEventListener("click", () => runPersonalAction(control.dataset.profileAction, control));
}

const personalDropzone = byID("profile-dropzone");
const personalPicker = byID("profile-files");
personalPicker.addEventListener("change", () => {
  const files = Array.from(personalPicker.files);
  personalPicker.value = "";
  uploadPersonalFiles(files);
});
for (const type of ["dragenter", "dragover"]) {
  personalDropzone.addEventListener(type, (event) => {
    event.preventDefault();
    personalDropzone.dataset.over = "true";
  });
}
personalDropzone.addEventListener("dragleave", (event) => {
  if (!(event.relatedTarget instanceof Node) || !personalDropzone.contains(event.relatedTarget)) personalDropzone.dataset.over = "false";
});
personalDropzone.addEventListener("drop", (event) => {
  event.preventDefault();
  personalDropzone.dataset.over = "false";
  uploadPersonalFiles(Array.from(event.dataTransfer.files));
});
