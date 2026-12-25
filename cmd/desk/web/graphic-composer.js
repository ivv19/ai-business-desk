"use strict";

(() => {
  const width = 900;
  const height = 1200;
  const inset = 62;
  const gap = 18;
  const bodyWidth = width - inset * 2;
  const fontFaces = {
    sans: '"Microsoft YaHei", "PingFang SC", "Noto Sans CJK SC", sans-serif',
    serif: '"Songti SC", SimSun, "Noto Serif CJK SC", serif'
  };
  const palettes = [
    { paper: "#f7f1e7", mat: "#ebe0d1", ink: "#372c24", muted: "#715d4b", accent: "#985f49" },
    { paper: "#eff2ee", mat: "#dce5df", ink: "#27362f", muted: "#50695d", accent: "#5c7967" },
    { paper: "#edf1f4", mat: "#dee6ee", ink: "#24354a", muted: "#54687c", accent: "#627f9e" },
    { paper: "#f6ebe9", mat: "#ecd9d6", ink: "#403031", muted: "#735959", accent: "#9b6470" }
  ];
  const recipeColors = {
    editorial: 0, hero: 2, split: 2, diagonal: 3, contact: 1, detail: 0,
    "strip-gallery": 2, stack: 0, asym: 1, postcard: 3, sequence: 1, story: 0
  };
  const coverPalettes = [
    { paper: "#f1eae0", mat: "#e4d9cb", ink: "#322720", muted: "#674f42", accent: "#995943", header: "#372b25", bright: "#f8eddf", highlight: "#ffc99d" },
    { paper: "#edf0e8", mat: "#dce3d7", ink: "#243329", muted: "#476455", accent: "#5c7967", header: "#29372f", bright: "#f0f3e9", highlight: "#c1deb4" },
    { paper: "#eaf0f4", mat: "#dae4eb", ink: "#253446", muted: "#4b6176", accent: "#557896", header: "#253647", bright: "#edf4fb", highlight: "#b5d7f2" },
    { paper: "#f2e9e6", mat: "#ebd9d3", ink: "#3c2c2a", muted: "#6d504f", accent: "#975f69", header: "#422f35", bright: "#fff0ea", highlight: "#ffcbcb" }
  ];
  const imageCache = new Map();
  const latestRender = new WeakMap();
  const stripMasters = new WeakMap();
  const segmenter = typeof Intl.Segmenter === "function" ? new Intl.Segmenter("zh", { granularity: "grapheme" }) : null;

  function pages(spec) {
    if (spec.format !== "pages" && spec.format !== "strip") return 1;
    const minimum = spec.format === "strip" ? 2 : 1;
    const fallback = spec.imageURLs?.length || minimum;
    const requested = Number(spec.page_count);
    return Math.max(minimum, Math.min(4, Number.isInteger(requested) && requested > 0 ? requested : fallback));
  }

  function normalize(spec) {
    const trimmed = (value) => String(value || "").trim().replace(/\s+/g, " ");
    const variation = (value) => Number.isSafeInteger(value) && value >= 0;
    const focal = (value) => Number.isFinite(value) ? Math.max(0, Math.min(100, value)) / 100 : .5;
    return {
      format: spec.format,
      recipe: Object.hasOwn(recipeColors, spec.recipe) ? spec.recipe : "editorial",
      font: ["sans", "serif", "vertical", "arc"].includes(spec.font) ? spec.font : "sans",
      page_count: pages(spec),
      imageURLs: (spec.imageURLs || []).filter(Boolean).slice(0, 4),
      title: trimmed(spec.title) || "标题位置",
      subtitle: trimmed(spec.subtitle),
      backgroundURL: spec.backgroundURL || "",
      variant: variation(spec.variant) ? spec.variant : 0,
      page_variants: spec.format === "pages" && Array.isArray(spec.page_variants)
        ? spec.page_variants.slice(0, 4).map((value) => variation(value) ? value : null) : [],
      crop_frames: spec.format !== "strip" && Array.isArray(spec.crop_frames)
        ? spec.crop_frames.slice(0, 16).map((value) => variation(value) && value <= 5 ? value : 0) : [],
      demo: Boolean(spec.demo),
      art_direction: ["photo", "story", "question"].includes(spec.art_direction) ? spec.art_direction : "",
      lead_index: variation(spec.lead_index) && spec.lead_index < 4 ? spec.lead_index : 0,
      focal_x: focal(spec.focal_x),
      focal_y: focal(spec.focal_y),
      protect_main: spec.protect_main === true
    };
  }

  function loadImage(source) {
    if (!source) return Promise.resolve(null);
    const url = new URL(source, location.href);
    if (url.origin !== location.origin || !["http:", "https:", "blob:"].includes(url.protocol)) {
      throw new Error("请选择当前工作台里的照片。");
    }
    if (imageCache.has(url.href)) return imageCache.get(url.href);
    const loading = new Promise((resolve, reject) => {
      const image = new Image();
      image.onload = () => resolve(image);
      image.onerror = () => reject(new Error("有照片或背景读不到，可以重新选择。"));
      image.src = url.href;
    });
    imageCache.set(url.href, loading);
    if (imageCache.size > 16) imageCache.delete(imageCache.keys().next().value);
    loading.catch(() => {
      if (imageCache.get(url.href) === loading) imageCache.delete(url.href);
    });
    return loading;
  }

  function surface(document, surfaceWidth = width) {
    const canvas = document.createElement("canvas");
    canvas.width = surfaceWidth;
    canvas.height = height;
    return canvas;
  }

  function characters(value) {
    return segmenter ? Array.from(segmenter.segment(value), (part) => part.segment) : Array.from(value);
  }

  function linesOf(context, value, maxWidth) {
    const lines = [];
    let line = "";
    for (const character of characters(value)) {
      if (line && context.measureText(line + character).width > maxWidth) {
        if (/^[，。！？；：、）》」』]/u.test(character)) {
          const previous = characters(line);
          const last = previous.pop();
          if (previous.length) {
            lines.push(previous.join("").trimEnd());
            line = last + character;
            continue;
          }
        }
        lines.push(line.trimEnd());
        line = "";
      }
      if (line || character.trim()) line += character;
    }
    if (line) lines.push(line.trimEnd());
    return lines;
  }

  function fit(context, value, maxWidth, maxLines, fontFace, weight, largest, smallest, maxHeight = Infinity) {
    let lines;
    for (let size = largest; ; size = Math.max(smallest, size - 2)) {
      context.font = `${weight} ${size}px ${fontFace}`;
      lines = linesOf(context, value, maxWidth);
      const limit = Math.min(maxLines, Math.max(1, Math.floor(maxHeight / Math.ceil(size * 1.17))));
      if (lines.length <= limit) return { lines, size };
      if (size === smallest) {
        maxLines = limit;
        break;
      }
    }
    const visible = lines.slice(0, maxLines);
    const last = characters(visible.pop());
    while (last.length && context.measureText(last.join("") + "…").width > maxWidth) last.pop();
    visible.push(last.join("") + "…");
    return { lines: visible, size: smallest };
  }

  function paintHorizontalTitle(context, spec, colors, area, align) {
    const fontFace = spec.font === "sans" ? fontFaces.sans : fontFaces.serif;
    const x = align === "center" ? area.x + area.w / 2 : area.x;
    const maxLines = area.h > 175 ? 3 : 2;
    const titleHeight = spec.subtitle ? area.h - 56 : area.h;
    const maximum = Math.min(84, Math.floor(titleHeight / 1.15));
    const title = fit(context, spec.title, area.w, maxLines, fontFace, 700, maximum, 30, titleHeight);
    context.textAlign = align;
    context.textBaseline = "top";
    context.fillStyle = colors.ink;
    let y = area.y;
    for (const line of title.lines) {
      context.fillText(line, x, y);
      y += Math.ceil(title.size * 1.17);
    }
    if (spec.subtitle && y + 21 < area.y + area.h) {
      context.fillStyle = colors.muted;
      const supporting = fit(context, spec.subtitle, area.w, 1, fontFaces.sans, 400, 31, 20);
      context.fillText(supporting.lines[0], x, y + 6);
    }
  }

  function paintArcTitle(context, spec, colors, area) {
    const letters = characters(spec.title);
    const size = Math.min(73, area.h * .40, area.w / (letters.length + 1));
    if (size < 30) return false;
    context.font = `700 ${size}px ${fontFaces.serif}`;
    const advance = letters.map((letter) => context.measureText(letter).width + size * .06);
    const textWidth = advance.reduce((total, value) => total + value, 0);
    if (textWidth > area.w) return false;
    const rise = size * .48;
    const centerY = area.y + size * .74 + rise;
    let x = area.x + (area.w - textWidth) / 2;
    context.textBaseline = "middle";
    context.textAlign = "center";
    for (const [index, letter] of letters.entries()) {
      const middle = x + advance[index] / 2;
      const portion = (middle - area.x - area.w / 2) / Math.max(1, textWidth / 2);
      context.save();
      context.translate(middle, centerY - rise * (1 - portion ** 2));
      context.rotate(portion * .22);
      context.fillStyle = colors.ink;
      context.fillText(letter, 0, 0);
      context.restore();
      x += advance[index];
    }
    if (spec.subtitle) {
      context.textBaseline = "top";
      context.fillStyle = colors.muted;
      const supporting = fit(context, spec.subtitle, area.w, 1, fontFaces.sans, 400, 27, 20);
      context.fillText(supporting.lines[0], area.x + area.w / 2, centerY + size * .62);
    }
    return true;
  }

  function paintTitle(context, spec, colors, area, align) {
    if (spec.font === "arc" && paintArcTitle(context, spec, colors, area)) return;
    paintHorizontalTitle(context, spec, colors, area, align);
  }

  function paintVerticalTitle(context, spec, colors, area) {
    const letters = characters(spec.title).filter((letter) => letter.trim());
    const size = Math.min(74, area.h / (letters.length * 1.13));
    context.fillStyle = colors.ink;
    context.textBaseline = "top";
    context.textAlign = "center";
    context.font = `700 ${size}px ${fontFaces.serif}`;
    const x = area.x + area.w / 2;
    letters.forEach((letter, index) => context.fillText(letter, x, area.y + index * size * 1.13, area.w));
  }

  function frame(x, y, w, h, shape = "") {
    return { x, y, w, h, shape };
  }

  function clipShape(context, area) {
    const { x, y, w, h, shape } = area;
    const shift = Math.min(65, w * .16);
    context.beginPath();
    context.moveTo(x + (shape === "falling" ? shift : 0), y);
    context.lineTo(x + w, y);
    context.lineTo(x + w - (shape === "rising" ? shift : 0), y + h);
    context.lineTo(x, y + h);
    context.closePath();
    context.clip();
  }

  function paintPhoto(context, image, area, colors, detail = false, crop = 0) {
    const { x, y, w, h, shape } = area;
    context.save();
    if (shape) clipShape(context, area);
    context.fillStyle = colors.mat;
    context.fillRect(x, y, w, h);
    if (image) {
      const ratio = Math.min(w / image.naturalWidth, h / image.naturalHeight);
      if (crop) {
        const fillScale = Math.max(w / image.naturalWidth, h / image.naturalHeight);
        const sw = Math.min(image.naturalWidth, Math.max(1, Math.round(w / fillScale)));
        const sh = Math.min(image.naturalHeight, Math.max(1, Math.round(h / fillScale)));
        const spareWidth = image.naturalWidth - sw;
        const spareHeight = image.naturalHeight - sh;
        const sx = crop === 2 ? 0 : crop === 3 ? spareWidth : Math.round(spareWidth / 2);
        const sy = crop === 4 ? 0 : crop === 5 ? spareHeight : Math.round(spareHeight / 2);
        context.drawImage(image, sx, sy, sw, sh, x, y, w, h);
      } else if (detail && image.naturalWidth >= w * 1.25 && image.naturalHeight >= h * 1.25) {
        const detailScale = Math.min(image.naturalWidth / w, image.naturalHeight / h, 1.52);
        const sw = Math.round(w * detailScale);
        const sh = Math.round(h * detailScale);
        const sx = Math.round((image.naturalWidth - sw) * .42);
        const sy = Math.round((image.naturalHeight - sh) * .46);
        context.drawImage(image, sx, sy, sw, sh, x, y, w, h);
      } else {
        const dw = Math.round(image.naturalWidth * ratio);
        const dh = Math.round(image.naturalHeight * ratio);
        context.drawImage(image, Math.round(x + (w - dw) / 2), Math.round(y + (h - dh) / 2), dw, dh);
      }
    }
    context.restore();
  }

  function row(x, y, w, h, count) {
    const tile = (w - gap * (count - 1)) / count;
    return Array.from({ length: count }, (_, index) => frame(Math.round(x + index * (tile + gap)), y, Math.round(tile), h));
  }

  function photoFrames(recipe, count, bounds) {
    const { x, y, w, h } = bounds;
    if (count === 1) return [bounds];
    if (recipe === "diagonal" || recipe === "asym" || recipe === "split") {
      const cut = Math.round((w - gap) * (recipe === "asym" ? .61 : .50));
      const sideX = x + cut + gap;
      const sideY = y + (recipe === "asym" ? 68 : 0);
      const sideH = h - (sideY - y);
      const right = Array.from({ length: count - 1 }, (_, item) => {
        const tileH = (sideH - (count - 2) * gap) / (count - 1);
        return frame(sideX, Math.round(sideY + item * (tileH + gap)), w - cut - gap, Math.round(tileH), recipe === "diagonal" ? "falling" : "");
      });
      return [frame(x, y, cut, h, recipe === "diagonal" ? "rising" : ""), ...right];
    }
    if (recipe === "contact" && count > 2) {
      const half = Math.floor((h - gap) / 2);
      return [...row(x, y, w, half, 2), ...row(x, y + half + gap, w, h - half - gap, count - 2)];
    }
    if (recipe === "story" && count === 2) {
      return [frame(x, y, Math.round(w * .66), h), frame(x + Math.round(w * .68), y + 80, Math.round(w * .32), h - 146)];
    }
    const split = Math.round(h * (recipe === "detail" ? .64 : .56));
    return [frame(x, y, w, split), ...row(x, y + split + gap, w, h - split - gap, count - 1)];
  }

  function photoSelection(spec, images, pageIndex) {
    if (spec.format === "cover") return images.slice(0, 1);
    if (spec.format === "collage") return images;
    const start = Math.floor(pageIndex * images.length / spec.page_count);
    const end = Math.max(start + 1, Math.floor((pageIndex + 1) * images.length / spec.page_count));
    return images.slice(start, end);
  }

  function backdrop(context, image, colors, copyBelow = false) {
    if (!image) return;
    context.save();
    context.globalAlpha = .58;
    context.drawImage(image, 0, 0, width, height);
    context.restore();
    context.fillStyle = `${colors.paper}c2`;
    context.fillRect(0, copyBelow ? 802 : 0, width, copyBelow ? 398 : 313);
  }

  function paintLabels(context, spec, colors, background, pageIndex, x = width - inset) {
    const labels = [];
    if (background && pageIndex === 0) labels.push("AI 生成背景");
    if (spec.demo) labels.push("示例素材");
    if (!labels.length) return;
    context.fillStyle = colors.muted;
    context.textAlign = "right";
    context.textBaseline = "top";
    context.font = `500 22px ${fontFaces.sans}`;
    context.fillText(labels.join(" · "), x, 1153);
  }

  function colorFor(spec) {
    return palettes[(recipeColors[spec.recipe] + spec.variant) % palettes.length];
  }

  function coverSelection(spec, images, pageIndex) {
    if (!spec.art_direction || spec.format === "strip" || !images.length) return photoSelection(spec, images, pageIndex);
    const lead = images[spec.lead_index] ? spec.lead_index : 0;
    const main = images[lead];
    const rest = images.filter((_, index) => index !== lead);
    if (pageIndex === 0) return spec.art_direction === "story" && rest.length ? [main, rest[0]] : [main];
    // Interior pages still use the remaining photos. The story inset may reappear at full size.
    return photoSelection({ ...spec, page_count: spec.page_count - 1 }, rest.length ? rest : [main], pageIndex - 1);
  }

  function coverPhoto(context, spec, image, area, colors, slot, zoom = 1, protect = false) {
    const crop = spec.crop_frames[slot];
    if (!image || crop || protect) {
      paintPhoto(context, image, area, colors, false, crop);
      return;
    }
    const { x, y, w, h } = area;
    const nativeWidth = image.naturalWidth;
    const nativeHeight = image.naturalHeight;
    const fill = Math.max(w / nativeWidth, h / nativeHeight);
    const showWhole = slot === 0 && (w / fill < nativeWidth * .38 || h / fill < nativeHeight * .38);
    if (showWhole) {
      paintPhoto(context, image, area, colors);
      return;
    }
    // Magnify only if the source contains at least as many pixels as the cropped frame.
    const scale = Math.max(fill, Math.min(1, fill * zoom));
    const sw = Math.min(nativeWidth, Math.max(1, Math.round(w / scale)));
    const sh = Math.min(nativeHeight, Math.max(1, Math.round(h / scale)));
    const sx = Math.round(Math.max(0, Math.min(nativeWidth - sw, nativeWidth * spec.focal_x - sw / 2)));
    const sy = Math.round(Math.max(0, Math.min(nativeHeight - sh, nativeHeight * spec.focal_y - sh / 2)));
    context.drawImage(image, sx, sy, sw, sh, x, y, w, h);
  }

  function coverTypography(context, spec, colors, area, question = false) {
    const letters = characters(spec.title);
    if (spec.font === "arc" && paintArcTitle(context, spec, colors, area)) return;
    if (spec.font === "vertical" && letters.length <= 15) {
      const columnCount = Math.ceil(letters.length / 5);
      const lineWidth = Math.floor(area.h / 5.3);
      for (let index = 0; index < columnCount; index++) {
        const column = letters.slice(index * 5, index * 5 + 5).join("");
        const x = area.x + (columnCount - index - 1) * lineWidth;
        // Each short column stays in the text area, so vertical type leaves the photo intact.
        const text = { ...spec, title: column };
        const columnHeight = Math.min(area.h, Math.ceil(lineWidth * 1.12 * characters(column).length));
        paintVerticalTitle(context, text, colors, frame(x, area.y, lineWidth, columnHeight));
      }
      const subWidth = area.w - columnCount * lineWidth - 24;
      if (spec.subtitle && subWidth >= 110) {
        const note = fit(context, spec.subtitle, subWidth, 2, fontFaces.sans, 500, 29, 22);
        context.fillStyle = colors.muted;
        context.textAlign = "left";
        note.lines.forEach((line, index) => context.fillText(line, area.x + columnCount * lineWidth + 24,
          area.y + Math.floor(area.h * .57) + index * Math.ceil(note.size * 1.22)));
      }
      return;
    }
    const face = spec.font === "sans" ? fontFaces.sans : fontFaces.serif;
    const titleHeight = area.h - (spec.subtitle ? 45 : 0);
    let title = fit(context, spec.title, area.w, 2, face, 700, question ? 102 : 78, 35, titleHeight);
    const shortQuestion = question && letters.length >= 7 && letters.length <= 17;
    const needsBalance = title.lines.length === 1 || characters(title.lines[1]).length <= 2;
    if (shortQuestion && needsBalance) {
      const divider = letters.findIndex((letter, index) => index >= 2 && index < letters.length - 3 && /[，｜：]/u.test(letter));
      let middle = divider >= 0 ? divider + 1 : Math.ceil(letters.length / 2);
      if (/^[，。！？；：、）》」』]/u.test(letters[middle])) middle++;
      const balanced = [letters.slice(0, middle).join("").trimEnd(), letters.slice(middle).join("").trimStart()];
      if (balanced.every((line) => context.measureText(line).width <= area.w)) title = { ...title, lines: balanced };
    }

    let y = area.y;
    context.textBaseline = "top";
    context.textAlign = "left";
    context.font = `700 ${title.size}px ${face}`;
    for (const [index, line] of title.lines.entries()) {
      context.fillStyle = question && index === 1 ? colors.highlight : colors.ink;
      context.fillText(line, area.x, y);
      y += Math.ceil(title.size * 1.17);
    }
    if (spec.subtitle && y + 28 < area.y + area.h) {
      const note = fit(context, spec.subtitle, area.w, 1, fontFaces.sans, 500, 29, 22);
      context.fillStyle = colors.muted;
      context.fillText(note.lines[0], area.x, y + 9);
    }
  }

  function coverInset(context, spec, image, area, colors, useSamePhoto) {
    const margin = 9;
    context.fillStyle = colors.paper;
    context.fillRect(area.x - margin, area.y - margin, area.w + margin * 2, area.h + margin * 2);
    const neutral = useSamePhoto ? spec : { ...spec, focal_x: .5, focal_y: .5 };
    coverPhoto(context, neutral, image, area, colors, 1, useSamePhoto ? 2.1 : 1.25, spec.protect_main);
  }

  function paintArtCover(context, spec, photos, background) {
    const colors = coverPalettes[spec.variant % coverPalettes.length];
    const [main, secondary] = photos;
    const question = spec.art_direction === "question";
    const story = spec.art_direction === "story";
    const variation = (spec.variant % 3) * 28;
    const useSamePhoto = story && photos.length === 1 && !spec.protect_main &&
      main.naturalWidth >= 1000 && main.naturalHeight >= 1000;
    const supportingPhoto = story ? secondary || (useSamePhoto ? main : null) : null;
    context.fillStyle = question ? colors.header : colors.paper;
    context.fillRect(0, 0, width, height);
    if (background) {
      context.save();
      context.globalAlpha = question ? .22 : .40;
      context.drawImage(background, 0, 0, width, height);
      context.restore();
    }

    if (question) {
      const photoY = 437 + variation;
      coverTypography(context, spec, { ...colors, ink: colors.bright, muted: colors.bright },
        frame(inset, 74, bodyWidth, photoY - 130), true);
      coverPhoto(context, spec, main, frame(0, photoY, width, height - photoY), colors, 0, 1.12, spec.protect_main);
    } else if (supportingPhoto) {
      const photoHeight = 792 - variation;
      coverPhoto(context, spec, main, frame(0, 0, width, photoHeight), colors, 0, 1, spec.protect_main || useSamePhoto);
      coverTypography(context, spec, colors, frame(inset, 870 - variation, 365, 231));
      coverInset(context, spec, supportingPhoto, frame(468, 615 - variation, 370, 485), colors, useSamePhoto);
    } else {
      const photoHeight = 915 - variation;
      coverPhoto(context, spec, main, frame(0, 0, width, photoHeight), colors, 0, 1.34, spec.protect_main);
      coverTypography(context, spec, colors, frame(inset, photoHeight + 45, bodyWidth, 180));
      context.fillStyle = colors.accent;
      context.fillRect(inset, 1137, 78, 3);
    }
    if (question && (background || spec.demo)) {
      context.fillStyle = colors.header;
      context.fillRect(555, height - 62, 345, 62);
    }
    paintLabels(context, spec, question ? { ...colors, muted: colors.bright } : colors, background, 0);
    return !main ? 0 : supportingPhoto ? 2 : 1;
  }

  function paintPage(context, spec, images, background, pageIndex) {
    const colors = colorFor(spec);
    context.fillStyle = colors.paper;
    context.fillRect(0, 0, width, height);
    const bare = spec.recipe === "hero";
    const centered = spec.recipe === "postcard" || spec.recipe === "story";
    const vertical = spec.font === "vertical" && characters(spec.title).length <= 13;
    const bottom = !vertical && (bare || spec.recipe === "stack" || (spec.recipe === "asym" && spec.variant % 2 === 1));
    backdrop(context, background, colors, bottom);
    const titleArea = frame(inset, bottom ? 844 : 93, bodyWidth, bottom ? 273 : 208);
    const offset = (spec.variant % 3) * 16;
    let opening = (bare ? 28 : inset) + offset;
    if (centered) opening = 102 + offset;
    if (spec.recipe === "detail") opening = 82 + offset;
    if (spec.recipe === "sequence") opening = 46 + offset;
    let bounds = frame(opening, bottom ? 54 + offset : 332 + offset, width - opening * 2, bottom ? 720 - offset : 790 - offset);
    if (vertical) {
      const side = spec.variant % 2 === 0 ? inset : width - inset - 120;
      bounds = frame(side === inset ? inset + 150 : inset, 92, bodyWidth - 150, 1000);
      paintVerticalTitle(context, spec, colors, frame(side, 96, 120, 938));
      if (spec.subtitle) {
        const supporting = fit(context, spec.subtitle, bounds.w, 1, fontFaces.sans, 400, 27, 20);
        context.textAlign = "left";
        context.textBaseline = "top";
        context.fillStyle = colors.muted;
        context.fillText(supporting.lines[0], bounds.x, 1110);
      }
    } else {
      context.fillStyle = colors.accent;
      context.fillRect(centered ? width / 2 - 30 : inset, titleArea.y - 28, 60, 5);
      paintTitle(context, spec, colors, titleArea, centered ? "center" : "left");
    }

    const selected = coverSelection(spec, images, pageIndex);
    const image = selected[0];
    const multiPhoto = photoFrames(spec.recipe, Math.max(2, selected.length), bounds);
    const allowDetail = spec.format === "collage" && selected.length === 1 &&
      image.naturalWidth >= multiPhoto[1].w * 1.25 && image.naturalHeight >= multiPhoto[1].h * 1.25;
    const chosenFrames = allowDetail || selected.length > 1 ? multiPhoto : [bounds];
    chosenFrames.forEach((area, index) => {
      const crop = spec.crop_frames[pageIndex * 4 + index];
      paintPhoto(context, selected[index] || image, area, colors, allowDetail && index > 0, crop);
    });
    paintLabels(context, spec, colors, background, pageIndex);
    return selected.length ? chosenFrames.length : 0;
  }

  function paintStrip(context, spec, images, background) {
    const colors = colorFor(spec);
    const masterWidth = spec.page_count * width;
    context.fillStyle = colors.paper;
    context.fillRect(0, 0, masterWidth, height);
    backdrop(context, background, colors);
    const baseline = spec.recipe === "asym" ? 355 : 319;
    context.fillStyle = colors.accent;
    context.fillRect(inset, baseline, masterWidth - inset * 2, spec.recipe === "sequence" ? 3 : 5);
    const title = spec.recipe === "asym" ? frame(139, 75, 630, 239) : frame(inset, 82, bodyWidth, 205);
    if (spec.font === "vertical" && characters(spec.title).length <= 6) {
      paintVerticalTitle(context, spec, colors, frame(inset, 82, 88, 206));
      if (spec.subtitle) {
        const supporting = fit(context, spec.subtitle, bodyWidth - 116, 2, fontFaces.sans, 400, 34, 22);
        context.textAlign = "left";
        context.fillStyle = colors.muted;
        supporting.lines.forEach((line, lineIndex) => context.fillText(line, inset + 116, 93 + lineIndex * 38));
      }
    } else {
      paintTitle(context, spec, colors, title, spec.recipe === "story" ? "center" : "left");
    }

    const photoY = (spec.recipe === "detail" ? 410 : spec.recipe === "asym" ? 438 : 362) + spec.variant % 3 * 14;
    const photoHeight = 1118 - photoY;
    const panorama = images.length === 1 && images[0].naturalWidth / images[0].naturalHeight >= masterWidth / photoHeight * .86;
    if (panorama) {
      paintPhoto(context, images[0], frame(inset, photoY, masterWidth - inset * 2, photoHeight), colors);
    } else {
      for (let pageIndex = 0; pageIndex < spec.page_count; pageIndex++) {
        const localX = pageIndex * width;
        const selected = photoSelection(spec, images, pageIndex);
        const center = spec.recipe === "sequence" ? 98 : 66;
        const stagger = spec.recipe === "asym" && pageIndex % 2 === 1 ? -58 : 0;
        const panel = frame(localX + center, photoY + stagger, width - center * 2, photoHeight);
        photoFrames(spec.recipe, Math.max(1, selected.length), panel).forEach((area, index) => {
          const styled = spec.recipe === "diagonal" ? { ...area, shape: pageIndex % 2 ? "falling" : "rising" } : area;
          paintPhoto(context, selected[index], styled, colors);
        });
      }
    }
    for (let index = 0; index < spec.page_count; index++) paintLabels(context, spec, colors, background, index, (index + 1) * width - inset);
  }

  function stripMaster(document, spec, images, background) {
    const key = JSON.stringify(spec);
    const cached = stripMasters.get(document);
    if (cached?.key === key) return cached.canvas;
    const canvas = surface(document, width * spec.page_count);
    paintStrip(canvas.getContext("2d"), spec, images, background);
    stripMasters.set(document, { key, canvas });
    return canvas;
  }

  async function render(canvas, spec, pageIndex = 0) {
    const token = {};
    latestRender.set(canvas, token);
    const layout = normalize(spec);
    if (!Number.isInteger(pageIndex) || pageIndex < 0 || pageIndex >= layout.page_count) {
      throw new Error("没有这一页，可以重新选择预览页。");
    }
    try {
      const [images, background] = await Promise.all([
        Promise.all(layout.imageURLs.map(loadImage)),
        layout.format === "strip" || pageIndex === 0 ? loadImage(layout.backgroundURL) : null
      ]);
      if (latestRender.get(canvas) !== token) return false;
      const buffer = surface(canvas.ownerDocument);
      const context = buffer.getContext("2d");
      let slots = 0;
      let usedAssets = 0;
      if (layout.format === "strip") {
        const master = stripMaster(canvas.ownerDocument, layout, images, background);
        context.drawImage(master, pageIndex * width, 0, width, height, 0, 0, width, height);
        usedAssets = photoSelection(layout, images, pageIndex).length;
      } else {
        const variant = layout.page_variants[pageIndex] ?? layout.variant;
        const selected = coverSelection(layout, images, pageIndex);
        const page = { ...layout, variant };
        slots = pageIndex === 0 && layout.art_direction ? paintArtCover(context, page, selected, background) :
          paintPage(context, page, images, background, pageIndex);
        usedAssets = selected.length;
      }
      canvas.width = width;
      canvas.height = height;
      canvas.getContext("2d").drawImage(buffer, 0, 0);
      canvas.dataset.slots = String(slots);
      canvas.dataset.usedAssets = String(usedAssets);
      return true;
    } catch (error) {
      if (latestRender.get(canvas) !== token) return false;
      throw error;
    }
  }

  window.GraphicComposer = { pages, render };
})();
