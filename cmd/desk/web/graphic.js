
"use strict";

(() => {
  const studio = byID("graphic-studio");
  const endpoint = "/api/owner/graphic/";
  const panes = [...studio.querySelectorAll("[data-graphic-pane]")];
  const steps = [...studio.querySelectorAll("[data-graphic-step]")];
  const tabs = [...studio.querySelectorAll("[data-graphic-source]")];
  const get = (name) => byID("graphic-" + name);
  const notice = (name, message = "", invalid = false) => setNotice(get(name), message, invalid);
  const fonts = ["sans", "serif", "vertical", "arc"];
  const recipeNames = ["editorial", "hero", "split", "diagonal", "contact", "detail", "strip-gallery", "stack", "asym", "postcard", "sequence", "story"];
  const artDirections = ["photo", "story", "question"];
  const fallbackRecipe = { cover: "editorial", collage: "split", pages: "sequence", strip: "strip-gallery" };
  const templateFor = {
    editorial: "margin", hero: "full", split: "compare", diagonal: "compare", contact: "sequence",
    detail: "detail", "strip-gallery": "sequence", stack: "margin", asym: "margin",
    postcard: "margin", sequence: "sequence", story: "guide"
  };
  const goalTitle = { inquiry: "先看看这个作品", visit: "找个时间来看看", save: "值得留着的细节", buy: "先把细节看清楚" };
  const pageTitles = { inquiry: "先说说你的需求", visit: "到店前想知道的事", save: "把喜欢的细节留下", buy: "选购前先看这里" };
  const demoNames = ["graphic-demo-coffee.jpg", "graphic-demo-interior.jpg"];
  const demoIDs = ["c35248ded83965ae4c0ac4b76012c78acc529d94766123cbdea25dec6c3399ed",
    "4d52cbc018706b775f670d80889f5b05a5349cce1cef93f38e69ae3d9f92666e"];
  const demoLabels = ["咖啡原照", "店内原照"];
  const routes = { 1: "1", 2: "2", 3: "3", working: "working" };
  let lifetime = 0;
  let active = false;
  let loaded = false;
  let busy = false;
  let step = "1";
  let assets = [];
  let saved = null;
  let plan = null;
  let historical = null;
  let pageIndex = 0;
  let versionChoices = [];
  let chosen = null;
  let refs = [];
  let webRefs = [];
  let referenceMode = "library";
  let seen = new Set();
  let webSeen = new Set();
  let refContext = "";
  let preferred = "";
  let modelAdvice = null;
  let assetCues = [];
  let copyWork = null;
  let localRun = 0;
  let webRun = 0;
  let visualRun = 0;
  let renderRun = 0;
  let localLoading = false;
  let noMore = false;
  let job = null;
  let pendingResult = false;
  let renderedPlan = "";
  let renderedPages = [];
  let backgroundReady = null;
  let backgroundRun = 0;
  let backgroundBusy = false;
  let backgroundOption = null;

  function selectedFormat() {
    const choice = get("format").querySelector("input:checked").value;
    return choice === "pages" ? get("pages-mode").value : choice;
  }

  function brief() {
    return get("brief").value.trim();
  }

  function inputs() {
    const format = selectedFormat();
    return {
      format, brief: brief(), goal: get("goal").value,
      page_count: ["pages", "strip"].includes(format) ? Number(get("page-count").value) : 1,
      assets: [...assets]
    };
  }

  function inputSignature(values = inputs()) {
    return JSON.stringify([values.format, values.goal, values.brief, values.page_count, values.assets.map((item) => item.id)]);
  }

  function payload(value) {
    const result = {
      brief: value.brief || "", goal: value.goal || "inquiry", template: value.template || "full",
      asset_ids: (value.assets || []).map((item) => item.id), title: (value.title || "").trim(),
      subtitle: (value.subtitle || "").trim(), caption: (value.caption || "").trim(),
      reference_id: value.reference_id || "", background_id: value.background?.id || ""
    };
    if (value.format) Object.assign(result, {
      format: value.format, recipe: value.recipe || fallbackRecipe[value.format],
      font: value.font || "sans", page_count: value.page_count,
      variant: value.variant || 0, page_variants: value.page_variants || [], crop_frames: value.crop_frames || []
    });
    if (value.art_direction) {
      result.art_direction = value.art_direction;
      result.lead_index = value.lead_index ?? 0;
      result.protect_main = Boolean(value.protect_main);
      if (Number.isInteger(value.focal_x) && Number.isInteger(value.focal_y)) {
        result.focal_x = value.focal_x;
        result.focal_y = value.focal_y;
      }
    }
    return result;
  }

  function signature(value) {
    return value ? JSON.stringify(payload(value)) : "";
  }

  function specs(value) {
    return { ...value, imageURLs: (value.assets || []).map((item) => item.url), backgroundURL: value.background?.url || "" };
  }

  function previewCount(value) {
    return value?.format ? window.GraphicComposer.pages(specs(value)) : 2;
  }

  function preview(canvas, value, index) {
    if (value.format) return window.GraphicComposer.render(canvas, specs(value), index);
    const urls = (value.assets || []).map((item) => item.url);
    return window.GraphicRenderer.render(canvas, index === 0 ? {
      template: value.template, title: value.title, subtitle: value.subtitle, page: 0,
      imageURL: urls[0], secondImageURL: urls[1], backgroundURL: value.background?.url
    } : {
      template: value.template, title: pageTitles[value.goal] || pageTitles.inquiry, subtitle: value.subtitle,
      imageURL: urls[1] || urls[0], secondImageURL: urls[2], page: 1
    });
  }

  function setStep(next, focus = true) {
    step = routes[next] || "1";
    for (const pane of panes) pane.hidden = pane.dataset.graphicPane !== step;
    for (const control of steps) {
      if (control.dataset.graphicStep === (step === "working" ? "3" : step)) control.setAttribute("aria-current", "step");
      else control.removeAttribute("aria-current");
    }
    update();
    if (focus && active) studio.querySelector('[data-graphic-pane="' + step + '"] h3')?.focus();
  }

  function update() {
    get("files").disabled = !loaded || busy || assets.length >= 4;
    get("library-toggle").disabled = !loaded || busy;
    get("demo").disabled = !loaded || busy;
    get("continue").disabled = !loaded || busy || !assets.length;
    get("clear").disabled = busy;
    get("page-options").hidden = get("format").querySelector("input:checked").value !== "pages";
    steps[1].disabled = !loaded || busy || !assets.length;
    steps[2].disabled = (!plan && !nextResult) || busy;
    get("generate").disabled = !chosen || !assets.length || Boolean(job) || busy;
    get("more").disabled = localLoading || referenceMode !== "search" && noMore;
    const target = historical || plan;
    get("save").disabled = busy || !target?.title?.trim() || !target?.assets?.length || renderedPlan !== signature(target) ||
      Boolean(historical && historical.approved_revision !== historical.revision);
    get("save").textContent = historical ? "下载这一版" : (saved?.approved_revision && signature(saved) === signature(plan) ? "下载样板" : "保存并下载");
    const approved = historical || (saved && signature(saved) === signature(plan) ? saved : null);
    get("download-copy").hidden = !approved?.approved_revision || approved.approved_revision !== approved.revision;
    get("download-copy").disabled = busy || renderedPlan !== signature(target);
    get("reroll").hidden = Boolean(historical);
    get("reroll").disabled = !plan || busy || Boolean(job);
    get("reroll-page").hidden = Boolean(historical) || plan?.format !== "pages";
    get("reroll-page").disabled = busy || Boolean(job);
    get("editor").hidden = Boolean(historical);
    get("new").hidden = !historical && !pendingResult;
    get("new").textContent = historical ? "回到当前样板" : "查看新样板";
    get("background-remove").hidden = !plan?.background || Boolean(historical);
    get("background-generate").disabled = backgroundBusy || busy || !plan;
    get("background-use").disabled = backgroundBusy || busy;
    for (const id of ["title", "subtitle", "caption", "crop-slot", "crop-mode"]) get(id).disabled = busy;
    get("font").disabled = busy || !plan?.format;
  }

  function setAssets() {
    get("asset-region").hidden = !assets.length;
    get("asset-count").textContent = "已选 " + assets.length + " 张";
    get("assets").replaceChildren(...assets.map((item, index) => {
      const card = el("article", "", "graphic-asset");
      const img = el("img");
      img.src = item.url;
      img.alt = "";
      const name = el("p", (index === 0 ? "主图 · " : "") + (demoLabels[demoIDs.indexOf(item.id)] || item.filename), "hint");
      name.title = item.filename;
      const controls = el("div", "", "actions");
      if (index) {
        const pin = button("设为主图", () => {
          if (busy) return;
          assets = [item, ...assets.filter((candidate) => candidate.id !== item.id)];
          setAssets();
        }, "graphic-link");
        pin.setAttribute("aria-label", "设为主图 · " + item.filename);
        controls.append(pin);
      }
      const remove = button("移出", () => {
        if (busy) return;
        assets = assets.filter((candidate) => candidate.id !== item.id);
        setAssets();
      }, "graphic-link");
      remove.setAttribute("aria-label", "移出 · " + item.filename);
      controls.append(remove);
      card.append(img, name, controls);
      return card;
    }));
    update();
  }

  async function addFiles(files, replace = false) {
    if (!loaded || busy || !files.length) return;
    const limit = replace ? 4 : 4 - assets.length;
    if (limit <= 0) return notice("upload-status", "已选满 4 张，可以先换下一张。", true);
    const started = lifetime;
    const errors = [];
    const added = [];
    busy = true;
    update();
    try {
      for (const file of files.slice(0, limit)) {
        if (started !== lifetime) return;
        notice("upload-status", "正在上传 " + file.name);
        const data = new FormData();
        data.set("file", file);
        try {
          added.push(await request(endpoint + "assets", "POST", data));
        } catch (error) {
          errors.push(file.name + " · " + error.message);
        }
      }
      if (started !== lifetime) return;
      if (added.length) {
        const byAsset = new Map((replace ? [] : assets).map((item) => [item.id, item]));
        for (const item of added) byAsset.set(item.id, item);
        assets = [...byAsset.values()];
        setAssets();
      }
      if (files.length > limit) errors.push("已达到 4 张照片上限。");
      notice("upload-status", errors.join(" "), Boolean(errors.length));
    } finally {
      if (started === lifetime) {
        busy = false;
        update();
      }
    }
  }

  async function loadDemo() {
    if (busy || !loaded) return;
    const started = lifetime;
    busy = true;
    update();
    notice("upload-status", "正在准备示例照片…");
    try {
      const files = await Promise.all(demoNames.map(async (name) => {
        const response = await fetch("/assets/" + name);
        if (!response.ok) throw new Error("示例照片暂时无法打开。");
        return new File([await response.blob()], name, { type: "image/jpeg" });
      }));
      if (started !== lifetime) return;
      busy = false;
      await addFiles(files, true);
      if (started !== lifetime) return;
      get("brief").value = "做一张咖啡店的图文，给想周末坐一坐的人看看饮品与空间。";
      get("goal").value = "visit";
      get("format").querySelector('[value="collage"]').checked = true;
      update();
    } catch (error) {
      if (started === lifetime) notice("upload-status", error.message, true);
    } finally {
      if (started === lifetime) {
        busy = false;
        update();
      }
    }
  }

  async function toggleLibrary(force = false) {
    if (!loaded || busy) return;
    const library = get("library");
    library.hidden = !force && !library.hidden;
    get("library-toggle").setAttribute("aria-expanded", String(!library.hidden));
    if (library.hidden) return;
    notice("library-status", "正在查找已经上传的照片…");
    const started = lifetime;
    try {
      const result = await request(endpoint + "assets");
      if (started !== lifetime) return;
      const items = result.items || [];
      get("library-items").replaceChildren(...items.map((item) => {
        const card = el("article", "", "graphic-asset");
        const image = el("img");
        image.src = item.url;
        image.alt = "";
        const use = button(assets.some((entry) => entry.id === item.id) ? "已选择" : "加入素材", () => {
          if (assets.length >= 4) return notice("library-status", "已选满 4 张，可以先换下一张。");
          if (assets.some((entry) => entry.id === item.id)) return;
          assets = [...assets, item];
          use.disabled = true;
          use.textContent = "已选择";
          setAssets();
        }, "graphic-link");
        use.disabled = assets.some((entry) => entry.id === item.id);
        card.append(image, el("p", item.filename, "hint"), use);
        return card;
      }));
      notice("library-status", items.length ? "" : "上传过的照片会在这里。");
    } catch (error) {
      if (started === lifetime) notice("library-status", error.message, true);
    }
  }

  function estimatedPhotoCount(values = inputs()) {
    if (values.format === "cover") return 1;
    return values.assets.length;
  }

  function initialAdvice(values = inputs()) {
    if (values.format === "strip") return "先看连续切页的试排，选中后再做整组。";
    if (values.assets.length > estimatedPhotoCount(values)) return "封面会挑一张主图。适合拼贴时，可以再用一张补充照片。";
    return "看同一组素材能讲哪件事。选中喜欢的方向，再做完整样板。";
  }

  function makePlan(values, card, suggested = {}) {
    const present = saved && inputSignature({
      ...saved,
      format: saved.format || "pages",
      page_count: saved.page_count || 2,
      assets: saved.assets || []
    }) === inputSignature(values);
    const art = artDirections.includes(card.art_direction) && values.format !== "strip";
    return {
      ...values, template: templateFor[card.recipe] || "margin", recipe: card.recipe,
      reference_id: card.id, font: card.font || "sans", variant: Number.isInteger(card.variant) ? card.variant : 0,
      page_variants: [], crop_frames: [],
      ...(art ? { art_direction: card.art_direction, lead_index: card.lead_index ?? 0,
        protect_main: Boolean(card.protect_main), focal_x: card.focal_x, focal_y: card.focal_y } : {}),
      title: (present && saved.reference_id === card.id && saved.title) || card.headline || (present && saved.title) || suggested.title || (demoIDs.every((id) => values.assets.some((asset) => asset.id === id)) ?
        "周末，留一杯给自己" : goalTitle[values.goal]),
      subtitle: (present && saved.reference_id === card.id ? saved.subtitle : art ? card.subheadline : suggested.subtitle) || "",
      caption: (present && saved.reference_id === card.id ? saved.caption : art ? card.caption : suggested.caption) || "", background: null
    };
  }

  function validCards(items) {
    return Array.isArray(items) ? items.filter((item) => typeof item.id === "string" &&
      recipeNames.includes(item.recipe) && fonts.includes(item.font)) : [];
  }

  function paintReferences() {
    const snapshot = inputs();
    for (const [root, entries] of [[get("references"), refs], [get("online-results"), webRefs]]) {
      root.replaceChildren(...entries.map((item) => {
        const row = el("article", "", "graphic-reference");
        row.toggleAttribute("data-selected", chosen?.id === item.id);
        row.dataset.referenceId = item.id;
        if (item.art_direction) row.dataset.artDirection = item.art_direction;
        const canvas = el("canvas");
        canvas.width = 900;
        canvas.height = 1200;
        canvas.setAttribute("aria-label", item.title + "试排图");
        const text = el("div", "", "graphic-ref-copy");
        const pick = button("用这个做样板", () => {
          if (job || busy) return;
          chosen = item;
          paintReferences();
          makeSample();
        }, "secondary");
        pick.setAttribute("aria-label", "用这个做样板 · " + item.title);
        text.append(el("strong", item.title), el("p", item.description || "", "hint"));
        if (item.source_url) {
          try {
            const href = new URL(item.source_url);
            if (href.protocol !== "https:") throw new Error("unsupported source");
            const source = el("a", "查看参考来源");
            source.href = href.href;
            source.target = "_blank";
            source.rel = "noopener noreferrer";
            text.append(source);
            if (item.evidence && item.source_kind === "web") text.append(el("small", item.evidence, "hint"));
          } catch {
            // An invalid URL does not prevent viewing the local composition.
          }
        }
        text.append(pick);
        row.append(canvas, text);
        preview(canvas, makePlan(snapshot, item), 0).then((rendered) => {
          const used = Number(canvas.dataset.usedAssets);
          if (rendered && snapshot.format === "collage" && used > 0 && used < snapshot.assets.length) {
            text.insertBefore(el("small", "封面用 " + used + " / " + snapshot.assets.length + " 张", "hint"), pick);
          }
        }).catch(() => row.classList.add("graphic-ref-unavailable"));
        return row;
      }));
    }
    update();
  }

  function queryFor(snapshot, used, preference = preferred) {
    const params = new URLSearchParams({ format: snapshot.format, count: String(snapshot.assets.length),
      goal: snapshot.goal, brief: snapshot.brief, preferred_recipe: preference });
    for (const id of used) params.append("seen", id);
    return endpoint + "recipes?" + params;
  }

  function coverOptions(snapshot, used) {
    if (snapshot.format === "strip") return request(queryFor(snapshot, used));
    const demonstrated = snapshot.assets.every((item) => demoIDs.includes(item.id));
    return request(endpoint + "cover-plans", "POST", {
      format: snapshot.format, goal: snapshot.goal, brief: snapshot.brief, ...(preferred ? { preferred_recipe: preferred } : {}),
      assets: snapshot.assets.map((item, index) => {
        const sample = demoIDs.indexOf(item.id);
        const cue = sample >= 0 ? { kind: sample === 0 ? "food" : "interior" } : assetCues[index];
        return { width: item.width, height: item.height, kind: cue?.kind || "", focus: cue?.focus || "" };
      }), seen: [...used], ...(demonstrated ? { demo: true } : {})
    });
  }

  async function fetchRecipes(more = false, silent = false) {
    if (localLoading && !silent) return;
    const snapshot = inputs();
    const context = inputSignature(snapshot);
    if (!snapshot.assets.length) return;
    const run = ++localRun;
    localLoading = true;
    if (!silent) notice("reference-status", more ? "正在换一批参考…" : "正在用你的照片试排…");
    update();
    try {
      const result = await coverOptions(snapshot, more ? seen : []);
      if (run !== localRun || context !== inputSignature()) return;
      const items = validCards(result.items);
      noMore = Boolean(result.exhausted);
      if (items.length) {
        refs = items;
        if (!chosen) chosen = { ...refs[0], implicit: true };
        else if (silent && !more) chosen = items.find((item) => item.id === chosen.id) || chosen;
        for (const item of items) seen.add(item.id);
        if (!silent) notice("reference-status", more && chosen && !items.some((item) => item.id === chosen.id) ?
          "已保留上一批选中的「" + chosen.title + "」。" : "");
        paintReferences();
        if (noMore && more) notice("reference-status", "这类参考已全部看过。可以换个创作要求，或找网上参考。");
      } else {
        notice("reference-status", "这类参考已经看完，可以按一句话从网上找。");
      }
    } catch (error) {
      if (run === localRun && !silent) notice("reference-status", error.message, true);
    } finally {
      if (run === localRun) {
        localLoading = false;
        update();
      }
    }
  }

  function setMode(mode) {
    referenceMode = mode;
    for (const tab of tabs) tab.setAttribute("aria-pressed", String(tab.dataset.graphicSource === mode));
    get("search").hidden = mode !== "search";
    get("reference-input").hidden = mode !== "reference";
    get("online-results").hidden = mode === "library";
    if (mode === "search" && !get("query").value) get("query").value = (modelAdvice?.query || brief()).slice(0, 200);
    update();
  }

  async function thumbnail(source) {
    const bitmap = source instanceof File ? await createImageBitmap(source) : null;
    try {
      const image = bitmap || new Image();
      if (!bitmap) {
        image.src = source;
        await image.decode();
      }
      const width = bitmap?.width || image.naturalWidth;
      const height = bitmap?.height || image.naturalHeight;
      const scale = Math.min(1, 540 / Math.max(width, height));
      const canvas = el("canvas");
      canvas.width = Math.max(1, Math.round(width * scale));
      canvas.height = Math.max(1, Math.round(height * scale));
      const context = canvas.getContext("2d");
      context.fillStyle = "#fff";
      context.fillRect(0, 0, canvas.width, canvas.height);
      context.drawImage(image, 0, 0, canvas.width, canvas.height);
      return canvas.toDataURL("image/jpeg", .76);
    } finally {
      bitmap?.close();
    }
  }

  async function analyze(kind, source = null) {
    const snapshot = inputs();
    const frame = inputSignature(snapshot);
    const run = ++visualRun;
    try {
      const photos = source ? [source] : snapshot.assets.slice(0, 4).map((item) => item.url);
      const images = await Promise.all(photos.map(thumbnail));
      if (run !== visualRun || frame !== inputSignature()) return;
      const result = await request(endpoint + "analyze", "POST", { kind, images, brief: snapshot.brief, goal: snapshot.goal });
      if (run !== visualRun || frame !== inputSignature()) return;
      modelAdvice = result;
      if (kind === "assets" && result.mode === "model" && Array.isArray(result.asset_cues)) assetCues = result.asset_cues;
      const base = initialAdvice(snapshot);
      notice("advice", result.suggestion ? base + " " + result.suggestion : base);
      if (recipeNames.includes(result.preferred_recipe)) {
        if (result.mode === "model" || snapshot.format === "strip") preferred = result.preferred_recipe;
        if (kind === "reference" || (step === "2" && seen.size <= 3 && (!chosen || chosen.implicit))) {
          if (chosen?.implicit) chosen = null;
          await fetchRecipes(false, true);
          if (kind === "reference" && run === visualRun) notice("reference-status", result.mode === "model" ?
            "已按参考截图把相关做法排在前面。" : "已按当前素材给出可用做法。");
        }
      } else if (kind === "reference") {
        notice("reference-status", result.mode === "model" ? "参考已读取，可从下方选择一种做法。" : "图片分析暂时不可用，可先选现成做法。");
      }
    } catch (error) {
      if (kind === "reference" && run === visualRun) notice("reference-status", "暂时无法分析这张图，已有参考仍然可以使用。", true);
    }
  }

  async function search(more = false, direct = "") {
    const snapshot = inputs();
    const frame = inputSignature(snapshot);
    const run = ++webRun;
    const query = get("query").value.trim() || snapshot.brief;
    if (!query && !direct) {
      notice("reference-status", "写一句风格或用途，就能继续找网上参考。");
      get("query").focus();
      return;
    }
    if (!more) webSeen = new Set();
    notice("reference-status", "正在查找可读取的公开资料，已有小样可以先用。");
    try {
      const result = await request(endpoint + "web-references", "POST", {
        brief: query, format: snapshot.format, count: snapshot.assets.length,
        seen: [...webSeen], ...(direct ? { url: direct } : {})
      });
      if (run !== webRun || frame !== inputSignature()) return;
      webRefs = validCards(result.items);
      for (const item of webRefs) webSeen.add(item.id);
      paintReferences();
      notice("reference-status", webRefs.length ? "已找到可核对的公开参考，点来源可以查看依据。" :
        direct ? "没有读取到可用的版式信息，可以上传参考截图。" :
          result.status === "unavailable" ? "网上参考暂时不可用，可以先用下面的版式。" :
            "这次没有更多可验证的参考，可以换一句描述。");
    } catch (error) {
      if (run === webRun) notice("reference-status", error.message, true);
    }
  }

  function startReferences() {
    if (!assets.length || busy || !loaded) return;
    historical = null;
    const snapshot = inputs();
    const context = inputSignature(snapshot);
    setStep("2");
    if (refContext === context && (refs.length || localLoading)) return;
    refContext = context;
    localRun++;
    webRun++;
    visualRun++;
    localLoading = false;
    refs = [];
    webRefs = [];
    chosen = null;
    seen = new Set();
    webSeen = new Set();
    noMore = false;
    preferred = "";
    modelAdvice = null;
    assetCues = [];
    setMode("library");
    get("query").value = snapshot.brief.slice(0, 200);
    notice("advice", initialAdvice(snapshot));
    paintReferences();
    fetchRecipes();
    analyze("assets");
    copyWork = snapshot.format === "strip" && snapshot.brief ?
      request(endpoint + "brief", "POST", { brief: snapshot.brief, goal: snapshot.goal }).catch(() => ({})) : Promise.resolve({});
  }



  function createCanvas() {
    const node = el("canvas");
    node.width = 900;
    node.height = 1200;
    return node;
  }

  function copyCanvas(target, source) {
    target.width = source.width;
    target.height = source.height;
    target.getContext("2d").drawImage(source, 0, 0);
  }

  function showCropControls(target, page) {
    const count = Number(page.dataset.slots || 0);
    const slot = get("crop-slot");
    get("crop").hidden = !count || Boolean(historical);
    if (!count || historical) return;
    const selected = Math.min(count - 1, Number(slot.value || 0));
    slot.replaceChildren(...Array.from({ length: count }, (_, index) => {
      const choice = el("option", "图框 " + (index + 1));
      choice.value = String(index);
      return choice;
    }));
    slot.value = String(selected);
    setCropMode(target);
  }

  function setCropMode(target = plan) {
    get("crop-mode").value = String(target?.crop_frames?.[pageIndex * 4 + Number(get("crop-slot").value)] || 0);
  }

  function rememberVariant() {
    const index = [...get("variants").children].findIndex((control) => control.getAttribute("aria-pressed") === "true");
    if (index >= 0) versionChoices[index] = plan;
  }

  function modifyCrop() {
    if (!plan?.format || plan.format === "strip" || busy || historical) return;
    const modes = Array.from({ length: plan.page_count * 4 }, (_, index) => plan.crop_frames?.[index] || 0);
    modes[pageIndex * 4 + Number(get("crop-slot").value)] = Number(get("crop-mode").value);
    plan = { ...plan, crop_frames: modes.some(Boolean) ? modes : [] };
    rememberVariant();
    clearBackgroundOption();
    paintResult();
  }

  async function renderPages(target, afterPage = () => {}) {
    const pages = [];
    for (let index = 0; index < previewCount(target); index++) {
      const page = createCanvas();
      if (!await preview(page, target, index)) throw new Error("这页还没有做好，可以重试。");
      pages.push(page);
      afterPage(page, index, previewCount(target));
    }
    return pages;
  }

  function configureEditor(target) {
    for (const id of ["title", "subtitle", "caption"]) get(id).value = target[id] || "";
    get("font").value = target.font || "sans";
    get("font").disabled = !target.format;
    get("demo-credit").hidden = !target.assets?.some((item) => demoIDs.includes(item.id));
  }

  function showVersionChoices() {
    get("variant-region").hidden = versionChoices.length < 2 || Boolean(historical);
    get("variants").replaceChildren(...versionChoices.map((value, index) => {
      const control = button(index === 0 ? "上一份样板" : "新做的样板", () => {
        if (busy || historical) return;
        plan = value;
        pageIndex = 0;
        clearBackgroundOption();
        configureEditor(plan);
        showVersionChoices();
        paintResult();
      }, "secondary");
      control.setAttribute("aria-pressed", String(signature(plan) === signature(value)));
      return control;
    }));
  }

  function showResult(target, pages) {
    pageIndex = Math.max(0, Math.min(pageIndex, pages.length - 1));
    copyCanvas(get("cover"), pages[pageIndex]);
    showCropControls(target, pages[pageIndex]);
    get("page-heading").textContent = "样板序列（" + pages.length + " 张）";
    if (historical) {
      get("preview-state").textContent = "第 " + target.revision + " 版 · " + (target.approved_revision === target.revision ? "已确认" : "仅保存");
    } else {
      const stored = saved && signature(saved) === signature(target);
      get("preview-state").textContent = stored ?
        "第 " + saved.revision + " 版 · " + (saved.approved_revision === saved.revision ? "已确认" : "仅保存") : "样板已做好，可以调整";
    }
    get("render-pages").replaceChildren(...pages.map((page, index) => {
      const pick = button("", () => {
        if (busy) return;
        pageIndex = index;
        showResult(target, pages);
      }, "");
      if (index === pageIndex) pick.setAttribute("aria-current", "page");
      pick.setAttribute("aria-label", index === 0 ? "看封面" : "看第 " + (index + 1) + " 页");
      const small = createCanvas();
      copyCanvas(small, page);
      pick.append(small, el("span", index === 0 ? "封面" : "第 " + (index + 1) + " 页"));
      return pick;
    }));
    renderedPlan = signature(target);
    renderedPages = pages;
    update();
  }

  function exportPath(revision) {
    return endpoint + "versions/" + revision + "/export";
  }

  async function readSnapshot(revision) {
    const reply = await fetch(exportPath(revision), { cache: "no-store" });
    if (reply.status === 404) return null;
    if (!reply.ok) throw new Error("暂时无法读取这版的下载文件。");
    return reply.blob();
  }

  async function keepSnapshot(revision, blob) {
    const reply = await fetch(exportPath(revision), {
      method: "PUT", headers: { "Content-Type": blob.type }, body: blob
    });
    if (!reply.ok) throw new Error("这版文件暂时无法保存，请重试下载。");
    return reply.status === 201 ? blob : await readSnapshot(revision);
  }

  let paintFrame = 0;
  async function paintResult(existing = null) {
    const target = historical || plan;
    if (!target || step !== "3" || !active) return;
    const key = signature(target);
    const run = ++renderRun;
    renderedPlan = "";
    update();
    try {
      const approved = historical || saved;
      let pages = existing;
      if (!pages && approved?.approved_revision === approved?.revision && approved?.revision && signature(approved) === key) {
        const storedFile = await readSnapshot(approved.revision).catch(() => null);
        if (storedFile) {
          const storedPages = await window.GraphicExport.snapshotPages(storedFile, document).catch(() => []);
          if (storedPages.length === previewCount(target)) {
            pages = storedPages;
            if (!historical) {
              const editable = await renderPages(target);
              for (const [index, page] of pages.entries()) page.dataset.slots = editable[index].dataset.slots || "0";
            }
          }
        }
      }
      if (!pages) pages = await renderPages(target);
      if (run !== renderRun || key !== signature(historical || plan) || !active || step !== "3") return;
      showResult(target, pages);
    } catch (error) {
      if (run === renderRun) notice("save-status", error.message || "无法完成预览，请检查素材。", true);
    }
  }

  function modifyCopy() {
    if (!plan || historical || busy) return;
    plan = { ...plan, title: get("title").value, subtitle: get("subtitle").value, caption: get("caption").value,
      font: plan.format ? get("font").value : undefined };
    rememberVariant();
    renderedPlan = "";
    clearBackgroundOption();
    update();
    cancelAnimationFrame(paintFrame);
    paintFrame = requestAnimationFrame(() => paintResult());
  }

  let failedTask = null;
  let nextResult = null;
  function showProgress(text, detail = "", failed = false) {
    get("progress").textContent = text;
    get("progress-detail").textContent = detail;
    get("progress").closest(".graphic-working-stage").toggleAttribute("data-failed", failed);
    get("retry").hidden = !failed;
  }

  function openResult(value, canvases = null, choices = []) {
    historical = null;
    plan = value;
    pageIndex = 0;
    versionChoices = choices;
    pendingResult = false;
    nextResult = null;
    renderedPlan = "";
    clearBackgroundOption();
    configureEditor(plan);
    showVersionChoices();
    notice("save-status");
    notice("global-status");
    setStep("3");
    paintResult(canvases);
  }

  async function prepareTask(task) {
    if (job || busy) return;
    job = task;
    failedTask = null;
    const begun = lifetime;
    const workingCanvas = get("working-cover");
    workingCanvas.hidden = true;
    get("working-skeleton").hidden = false;
    showProgress("正在安排照片");
    setStep("working");
    const keep = () => job === task && begun === lifetime;
    try {
      await new Promise((resolve) => requestAnimationFrame(resolve));
      let candidate = task.next;
      if (!candidate) candidate = makePlan(task.inputs, task.card, await task.copy);
      if (!keep()) return;
      showProgress("正在裁切拼接", candidate.page_count + " 张样板");
      const pages = await renderPages(candidate, (page, index, count) => {
        if (!keep()) return;
        if (index === 0) {
          copyCanvas(workingCanvas, page);
          workingCanvas.hidden = false;
          get("working-skeleton").hidden = true;
        }
        if (count > 1) showProgress(index + 1 === count ? "正在检查预览" : "正在排后续页面",
          "已排好 " + (index + 1) + " / " + count + " 张");
      });
      if (!keep()) return;
      showProgress("预览已做好");
      const previous = task.base ? [task.base, candidate] : [];
      if (active && step === "working" && (!task.inputs || inputSignature() === inputSignature(task.inputs))) {
        openResult(candidate, pages, previous);
        if (task.page != null) {
          pageIndex = task.page;
          paintResult(pages);
        }
      } else {
        nextResult = { candidate, pages, previous };
        pendingResult = true;
        notice("global-status", "样板已做好。点「看样板」可以继续。");
      }
    } catch (error) {
      if (!keep()) return;
      failedTask = task;
      showProgress("这次没有排完", error.message || "可以重试，之前的样板仍然可用。", true);
      if (step !== "working") notice("global-status", "样板还没有排完，可以回到参考再试。", true);
    } finally {
      if (keep()) {
        job = null;
        update();
      }
    }
  }

  function makeSample() {
    if (!chosen || !assets.length || job || busy) return;
    prepareTask({ inputs: inputs(), card: chosen, copy: copyWork || Promise.resolve({}) });
  }

  async function reroll(onlyPage = false) {
    if (!plan || job || busy || historical) return;
    const base = plan;
    if (onlyPage) {
      const pages = Array.from({ length: previewCount(base) }, (_, index) => base.page_variants?.[index] ?? (base.variant || 0));
      pages[pageIndex] = (pages[pageIndex] + 1) % 10001;
      await prepareTask({ next: { ...base, page_variants: pages }, base, page: pageIndex });
      return;
    }
    const format = base.format || "pages";
    let candidates = [...refs, ...webRefs].filter((item) => item.format === format && item.id !== base.reference_id);
    if (format !== "strip" && !candidates.some((item) => item.art_direction)) {
      try {
        const proposed = await coverOptions({ ...base, format }, new Set(base.reference_id ? [base.reference_id] : []));
        if (base !== plan || historical || busy || job) return;
        candidates = [...validCards(proposed.items), ...candidates];
      } catch {
        // The existing composition can still produce a variant offline.
      }
    }
    const alternative = candidates.find((item) => item.art_direction && item.art_direction !== base.art_direction) || candidates[0];
    const altered = {
      ...base, format, recipe: alternative?.recipe || base.recipe || fallbackRecipe[format], font: base.font || "sans",
      page_count: base.page_count || 2, variant: ((base.variant || 0) + 1) % 10001, page_variants: []
    };
    if (alternative) {
      altered.template = templateFor[alternative.recipe];
      altered.reference_id = alternative.id;
      altered.crop_frames = [];
      if (alternative.art_direction) {
        const previous = [...refs, ...webRefs].find((item) => item.id === base.reference_id);
        const proposed = makePlan({ ...base, format }, alternative);
        for (const field of ["art_direction", "lead_index", "focal_x", "focal_y", "protect_main"]) altered[field] = proposed[field];
        if (previous?.headline === base.title) altered.title = proposed.title;
        if (previous && (previous.subheadline || "") === (base.subtitle || "")) altered.subtitle = proposed.subtitle;
        if (previous && (previous.caption || "") === (base.caption || "")) altered.caption = proposed.caption;
      }
    }
    await prepareTask({ next: altered, base });
  }

  async function saveAndDownload(onlyCaption = false) {
    if (busy || get(onlyCaption ? "download-copy" : "save").disabled) return;
    const target = historical || plan;
    const expected = signature(target);
    const previewPages = renderedPages;
    const begun = lifetime;
    let reviewed = historical || saved;
    busy = true;
    update();
    notice("save-status", historical ? "正在准备这一版的下载…" : "正在检查并准备下载…");
    try {
      if (!historical && signature(reviewed) !== expected) {
        const result = await request(endpoint + "draft", "PUT", { ...payload(target), revision: saved?.revision || 0 });
        if (begun !== lifetime) return;
        reviewed = result.draft;
        saved = reviewed;
      }
      if (!reviewed || signature(reviewed) !== expected) throw new Error("当前样板已有变化，请刷新后确认。");
      if (!historical && reviewed.approved_revision !== reviewed.revision) {
        const result = await request(endpoint + "approve", "POST", { revision: reviewed.revision });
        if (begun !== lifetime) return;
        reviewed = result.draft;
        saved = reviewed;
      }
      const result = await request(endpoint + "versions/" + reviewed.revision);
      if (begun !== lifetime) return;
      const confirmed = result.draft;
      if (confirmed?.revision !== reviewed.revision || confirmed.approved_revision !== reviewed.revision ||
        signature(confirmed) !== expected) throw new Error("这版尚未确认，暂时没有可下载文件。");
      const caption = [confirmed.title, confirmed.subtitle, confirmed.caption].filter(Boolean).join("\n\n");
      if (onlyCaption) {
        window.GraphicExport.download(new Blob([caption], { type: "text/plain;charset=utf-8" }), "图文-第" + confirmed.revision + "版文案.txt");
        notice("save-status", "已开始下载本版文案。");
        return;
      }
      let download = await readSnapshot(confirmed.revision);
      if (!download) {
        const files = await Promise.all(previewPages.map(async (page, index) => ({
          name: String(index + 1).padStart(2, "0") + (index === 0 ? "-封面.png" : "-内页.png"), blob: await window.GraphicExport.png(page)
        })));
        if (files.length > 1) files.push({ name: "发布文案.txt", blob: new Blob([caption], { type: "text/plain;charset=utf-8" }) });
        const candidate = files.length === 1 ? files[0].blob : await window.GraphicExport.bundle(files);
        download = await keepSnapshot(confirmed.revision, candidate);
      }
      if (!download) throw new Error("下载文件尚未保存，请重试。");
      if (begun !== lifetime || expected !== signature(historical || plan)) return;
      window.GraphicExport.download(download, "图文-第" + confirmed.revision + "版" + (download.type === "image/png" ? ".png" : ".zip"));
      notice("save-status", "第 " + confirmed.revision + " 版已确认并开始下载。");
      if (step === "3") get("preview-state").textContent = "第 " + confirmed.revision + " 版 · 已确认";
    } catch (error) {
      if (begun === lifetime) notice("save-status", error.status === 409 ?
        "另一处已经保存了较新的版本，刷新后可在历史里查看。" : error.message, true);
    } finally {
      if (begun === lifetime) {
        busy = false;
        update();
      }
    }
  }

  let historyRun = 0;
  async function toggleHistory() {
    if (!loaded || busy) return;
    const panel = get("history");
    panel.hidden = !panel.hidden;
    get("history-toggle").setAttribute("aria-expanded", String(!panel.hidden));
    if (panel.hidden) return;
    const begun = lifetime;
    notice("history-status", "正在读取已保存的版本…");
    try {
      const result = await request(endpoint + "versions");
      if (begun !== lifetime || panel.hidden) return;
      const items = result.items || [];
      get("history-list").replaceChildren(...items.map((item) => button(
        "第 " + item.revision + " 版 · " + (item.title || "未命名") + " · " +
        (item.approved_revision === item.revision ? "已确认" : "仅保存"), () => viewHistory(item.revision), "secondary")));
      notice("history-status", items.length ? "" : "还没有已保存的样板。");
    } catch (error) {
      if (begun === lifetime) notice("history-status", error.message, true);
    }
  }

  async function viewHistory(revision) {
    if (busy) return;
    const run = ++historyRun;
    const begun = lifetime;
    try {
      const result = await request(endpoint + "versions/" + revision);
      if (run !== historyRun || begun !== lifetime || !result.draft) return;
      historical = result.draft;
      pageIndex = 0;
      get("history").hidden = true;
      get("history-toggle").setAttribute("aria-expanded", "false");
      get("demo-credit").hidden = !historical.assets?.some((item) => demoIDs.includes(item.id));
      showVersionChoices();
      notice("save-status", historical.approved_revision === historical.revision ? "" : "这一版只保存了草稿，确认后的版本可以下载。");
      setStep("3");
      paintResult();
    } catch (error) {
      if (run === historyRun) notice("history-status", error.message, true);
    }
  }

  function goToPreview() {
    if (nextResult) {
      openResult(nextResult.candidate, nextResult.pages, nextResult.previous);
    } else if (plan) {
      historical = null;
      configureEditor(plan);
      showVersionChoices();
      setStep("3");
      paintResult();
    }
  }

  async function backgroundCapability() {
    if (!get("background-panel").open || historical) return;
    if (backgroundReady !== null) return showBackgroundCapability();
    const begun = lifetime;
    notice("background-status", "正在查看背景服务…");
    try {
      const result = await request(endpoint + "backgrounds/capability");
      if (begun !== lifetime) return;
      backgroundReady = Boolean(result.available);
      showBackgroundCapability();
    } catch (error) {
      if (begun === lifetime) notice("background-status", error.message, true);
    }
  }

  function showBackgroundCapability() {
    get("background-controls").hidden = !backgroundReady;
    notice("background-status", backgroundReady ? "只生成背景，会继续使用你的原照和文字。" : "AI 背景服务尚未接通，可以照常使用原图排版。");
  }

  function clearBackgroundOption() {
    backgroundRun++;
    backgroundBusy = false;
    backgroundOption = null;
    get("background-comparison").hidden = true;
  }

  async function generateBackground() {
    if (!backgroundReady || !plan || backgroundBusy || busy || historical) return;
    const target = plan;
    const run = ++backgroundRun;
    backgroundBusy = true;
    backgroundOption = null;
    get("background-comparison").hidden = true;
    notice("background-status", "正在做背景，可以继续看当前封面。");
    update();
    try {
      const image = await request(endpoint + "backgrounds", "POST", { template: target.template, style: get("background-style").value });
      if (run !== backgroundRun || plan !== target) return;
      if (!/^[a-f0-9]{64}$/.test(image?.id || "") || image.url !== endpoint + "backgrounds/" + image.id) throw new Error("没有收到可用的背景。");
      const candidate = { ...target, background: image };
      const pair = await Promise.all([
        preview(get("background-original"), target, 0), preview(get("background-option"), candidate, 0)
      ]);
      if (run !== backgroundRun || plan !== target || !pair.every(Boolean)) return;
      backgroundOption = candidate;
      get("background-comparison").hidden = false;
      notice("background-status", "比较两张封面，选用后才写进样板。");
    } catch (error) {
      if (run === backgroundRun) notice("background-status", error.message, true);
    } finally {
      if (run === backgroundRun) {
        backgroundBusy = false;
        update();
      }
    }
  }

  function adoptBackground() {
    if (!backgroundOption || busy) return;
    plan = backgroundOption;
    rememberVariant();
    clearBackgroundOption();
    notice("background-status", "背景已用于封面，可以检查后保存。");
    paintResult();
  }

  function loadSaved(draft, suggestedBrief = "") {
    saved = draft;
    plan = draft;
    assets = draft?.assets || [];
    get("brief").value = draft?.brief || suggestedBrief;
    get("goal").value = draft?.goal || "inquiry";
    const format = draft ? draft.format || "pages" : "cover";
    get("format").querySelector('[value="' + (format === "strip" ? "pages" : format) + '"]').checked = true;
    get("pages-mode").value = format === "strip" ? "strip" : "pages";
    get("page-count").value = String(Math.max(2, draft?.page_count || 2));
    setAssets();
  }

  function hideStudio() {
    active = false;
    studio.hidden = true;
    byID("content-workbench-heading").hidden = false;
    byID("content-classic-tools").hidden = false;
  }

  window.hideGraphicStudio = hideStudio;
  window.resetGraphicStudio = () => {
    lifetime++;
    localRun++;
    webRun++;
    visualRun++;
    renderRun++;
    historyRun++;
    loaded = false;
    busy = false;
    job = null;
    pendingResult = false;
    nextResult = null;
    failedTask = null;
    historical = null;
    refContext = "";
    refs = [];
    webRefs = [];
    versionChoices = [];
    chosen = null;
    renderedPages = [];
    backgroundReady = null;
    clearBackgroundOption();
    for (const name of ["history", "library"]) get(name).hidden = true;
    for (const name of ["history-toggle", "library-toggle"]) get(name).setAttribute("aria-expanded", "false");
    for (const name of ["global-status", "save-status", "upload-status", "reference-status", "background-status"]) notice(name);
    loadSaved(null);
    setStep("1", false);
    hideStudio();
  };

  window.openGraphicStudio = async (suggestedBrief = "") => {
    if (state.view !== "content") await switchView("content");
    if (workspace.hidden || state.view !== "content") return;
    active = true;
    byID("content-workbench-heading").hidden = true;
    byID("content-classic-tools").hidden = true;
    studio.hidden = false;
    if (loaded || busy) {
      if (pendingResult) setStep("2");
      else if (step === "3") paintResult();
      get("heading").focus();
      return;
    }
    const begun = lifetime;
    busy = true;
    update();
    try {
      const result = await request(endpoint + "draft");
      if (begun !== lifetime) return;
      loaded = true;
      loadSaved(result.draft, suggestedBrief);
      if (plan) notice("global-status", "有上次保存的样板，点「看样板」继续。");
      setStep("1");
    } catch (error) {
      if (begun === lifetime) notice("global-status", error.message, true);
    } finally {
      if (begun === lifetime) {
        busy = false;
        update();
      }
    }
  };

  get("back").addEventListener("click", () => { hideStudio(); byID("open-graphic").focus(); });
  byID("open-graphic").addEventListener("click", () => window.openGraphicStudio());
  byID("open-graphic-library").addEventListener("click", async () => {
    await window.openGraphicStudio();
    setStep("1");
    toggleLibrary(true);
  });
  get("demo").addEventListener("click", loadDemo);
  get("clear").addEventListener("click", () => { if (!busy) { assets = []; setAssets(); } });
  get("format").addEventListener("change", update);
  get("files").addEventListener("change", (event) => {
    const files = [...event.currentTarget.files];
    event.currentTarget.value = "";
    addFiles(files);
  });
  get("library-toggle").addEventListener("click", () => toggleLibrary());
  for (const type of ["dragenter", "dragover"]) get("drop").addEventListener(type, (event) => {
    event.preventDefault();
    get("drop").dataset.over = "true";
  });
  get("drop").addEventListener("dragleave", (event) => {
    if (!event.currentTarget.contains(event.relatedTarget)) delete event.currentTarget.dataset.over;
  });
  get("drop").addEventListener("drop", (event) => {
    event.preventDefault();
    delete event.currentTarget.dataset.over;
    addFiles([...event.dataTransfer.files]);
  });
  steps[0].addEventListener("click", () => setStep("1"));
  steps[1].addEventListener("click", startReferences);
  steps[2].addEventListener("click", goToPreview);
  get("continue").addEventListener("click", startReferences);
  get("return-source").addEventListener("click", () => setStep("1"));
  get("leave").addEventListener("click", () => setStep("2"));
  for (const tab of tabs) tab.addEventListener("click", () => setMode(tab.dataset.graphicSource));
  get("more").addEventListener("click", () => referenceMode === "search" ? search(true) : fetchRecipes(true));
  get("search").addEventListener("submit", (event) => { event.preventDefault(); search(); });
  get("reference-url-form").addEventListener("submit", (event) => {
    event.preventDefault();
    const url = get("reference-url").value.trim();
    if (url) search(false, url);
    else notice("reference-status", "先粘贴参考来源的公开链接。");
  });
  get("reference-file").addEventListener("change", (event) => {
    const file = event.currentTarget.files[0];
    event.currentTarget.value = "";
    if (file) {
      notice("reference-status", "正在读截图的构图和文字布局…");
      analyze("reference", file);
    }
  });
  get("generate").addEventListener("click", makeSample);
  get("retry").addEventListener("click", () => { if (failedTask) prepareTask(failedTask); });
  get("new").addEventListener("click", goToPreview);
  get("history-toggle").addEventListener("click", toggleHistory);
  get("reroll").addEventListener("click", () => reroll());
  get("reroll-page").addEventListener("click", () => reroll(true));
  get("save").addEventListener("click", () => saveAndDownload());
  get("download-copy").addEventListener("click", () => saveAndDownload(true));
  get("crop-slot").addEventListener("change", () => setCropMode());
  get("crop-mode").addEventListener("change", modifyCrop);
  for (const id of ["title", "subtitle", "caption", "font"]) get(id).addEventListener("input", modifyCopy);
  get("background-panel").addEventListener("toggle", backgroundCapability);
  get("background-generate").addEventListener("click", generateBackground);
  get("background-use").addEventListener("click", adoptBackground);
  get("background-keep").addEventListener("click", () => { clearBackgroundOption(); notice("background-status", "已保留当前封面。"); });
  get("background-remove").addEventListener("click", () => {
    if (!plan || busy) return;
    plan = { ...plan, background: null };
    rememberVariant();
    clearBackgroundOption();
    paintResult();
  });
  update();
})();

