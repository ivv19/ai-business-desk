"use strict";

(() => {
  const width = 900;
  const height = 1200;
  const font = '"Microsoft YaHei", "PingFang SC", "Noto Sans CJK SC", sans-serif';
  const imageCache = new Map();
  const currentRender = new WeakMap();
  const segmenter = typeof Intl.Segmenter === "function" ? new Intl.Segmenter("zh", { granularity: "grapheme" }) : null;

  const palettes = {
    full:     { paper: "#fbf6ed", mat: "#efe5d7", ink: "#292820", muted: "#695e50", accent: "#8b583e" },
    margin:   { paper: "#f5f1e7", mat: "#e8e1d3", ink: "#343025", muted: "#655d4e", accent: "#907144" },
    detail:   { paper: "#f2f4ee", mat: "#e2e8dd", ink: "#243428", muted: "#566258", accent: "#526d56" },
    sequence: { paper: "#f4f2eb", mat: "#e8e2d5", ink: "#302c23", muted: "#635c4c", accent: "#835a38" },
    compare:  { paper: "#edf1f3", mat: "#dce4e9", ink: "#223544", muted: "#536471", accent: "#526e80" },
    guide:    { paper: "#f1f2e9", mat: "#e2e7d6", ink: "#28382f", muted: "#536252", accent: "#526b47" }
  };

  function loadImage(value) {
    if (!value) return Promise.resolve(null);
    const url = new URL(value, location.href);
    if (url.origin !== location.origin || !["http:", "https:", "blob:"].includes(url.protocol)) {
      throw new Error("请选择当前工作台中的照片。");
    }
    const cached = imageCache.get(url.href);
    if (cached) {
      imageCache.delete(url.href);
      imageCache.set(url.href, cached);
      return cached;
    }
    const loaded = new Promise((resolve, reject) => {
      const image = new Image();
      image.onload = () => resolve(image);
      image.onerror = () => reject(new Error("这张照片暂时无法读取，请重新选择。"));
      image.src = url.href;
    });
    imageCache.set(url.href, loaded);
    if (imageCache.size > 6) imageCache.delete(imageCache.keys().next().value);
    loaded.catch(() => {
      if (imageCache.get(url.href) === loaded) imageCache.delete(url.href);
    });
    return loaded;
  }

  function graphemes(value) {
    return segmenter ? Array.from(segmenter.segment(value), (part) => part.segment) : Array.from(value);
  }

  function wrapText(context, value, availableWidth) {
    const lines = [];
    for (const paragraph of value.split(/\r?\n/)) {
      let line = "";
      for (const letter of graphemes(paragraph)) {
        if (line && context.measureText(line + letter).width > availableWidth) {
          lines.push(line.trimEnd());
          line = "";
        }
        if (line || letter.trim()) line += letter;
      }
      lines.push(line.trimEnd());
    }
    return lines;
  }

  function fitText(context, value, availableWidth, lineLimit, maximum, minimum, weight) {
    let lines = [];
    let size = maximum;
    for (; size >= minimum; size -= 2) {
      context.font = `${weight} ${size}px ${font}`;
      lines = wrapText(context, value, availableWidth);
      if (lines.length <= lineLimit) return { lines, lineHeight: Math.ceil(size * 1.27) };
    }
    const shown = lines.slice(0, lineLimit);
    const last = graphemes(shown.pop());
    while (last.length && context.measureText(last.join("") + "…").width > availableWidth) last.pop();
    shown.push(last.join("") + "…");
    return { lines: shown, lineHeight: Math.ceil(minimum * 1.27) };
  }

  function paintCopy(context, spec, colors, x, y, availableWidth, headingSize) {
    const heading = fitText(context, spec.title, availableWidth, 3, headingSize, 36, 700);
    context.fillStyle = colors.ink;
    for (const line of heading.lines) {
      context.fillText(line, x, y);
      y += heading.lineHeight;
    }
    if (!spec.subtitle) return y;
    y += 14;
    const description = fitText(context, spec.subtitle, availableWidth, 4, 34, 24, 400);
    context.fillStyle = colors.muted;
    for (const line of description.lines) {
      context.fillText(line, x, y);
      y += description.lineHeight;
    }
    return y;
  }

  function photo(context, image, colors, x, y, areaWidth, areaHeight) {
    context.fillStyle = colors.mat;
    context.fillRect(x, y, areaWidth, areaHeight);
    if (image) {
      // A contain fit keeps the entire original subject visible in every preset.
      const ratio = Math.min(areaWidth / image.naturalWidth, areaHeight / image.naturalHeight);
      const drawWidth = Math.round(image.naturalWidth * ratio);
      const drawHeight = Math.round(image.naturalHeight * ratio);
      context.drawImage(image, Math.round(x + (areaWidth - drawWidth) / 2), Math.round(y + (areaHeight - drawHeight) / 2), drawWidth, drawHeight);
      return;
    }
    context.strokeStyle = colors.accent;
    context.lineWidth = 2;
    context.setLineDash([8, 8]);
    context.strokeRect(x + 16, y + 16, areaWidth - 32, areaHeight - 32);
    context.setLineDash([]);
    context.fillStyle = colors.muted;
    context.font = `500 27px ${font}`;
    context.textAlign = "center";
    context.fillText("照片位置", x + areaWidth / 2, y + areaHeight / 2 - 14);
    context.textAlign = "left";
  }

  function paintBackdrop(context, background, paper, photoFirst) {
    context.save();
    context.globalAlpha = .55;
    context.drawImage(background, 0, 0, width, height);
    context.restore();

    // Keep the generated texture visible around the photo and soften it behind the copy.
    const veil = context.createLinearGradient(0, 0, 0, height);
    const copyTint = `${paper}d8`;
    const photoTint = `${paper}20`;
    if (photoFirst) {
      veil.addColorStop(.60, photoTint);
      veil.addColorStop(.66, copyTint);
    } else {
      veil.addColorStop(.34, copyTint);
      veil.addColorStop(.55, photoTint);
    }
    context.fillStyle = veil;
    context.fillRect(0, 0, width, height);
  }

  function paintPoster(context, spec, image, second, background) {
    const { template } = spec;
    const colors = Object.hasOwn(palettes, template) ? palettes[template] : palettes.full;
    const inset = 66;
    const contentWidth = width - inset * 2;
    const contentBottom = 1113;
    context.textBaseline = "top";
    context.fillStyle = colors.paper;
    context.fillRect(0, 0, width, height);

    const photoFirst = template === "full" || (template === "detail" && !spec.page);
    if (background) paintBackdrop(context, background, colors.paper, photoFirst);
    if (photoFirst) {
      const photoInset = template === "full" ? 0 : inset;
      photo(context, image, colors, photoInset, photoInset, width - photoInset * 2, 713 - photoInset);
      context.fillStyle = colors.accent;
      context.fillRect(inset, 766, 53, 5);
      paintCopy(context, spec, colors, inset, 797, contentWidth, 70);
    } else {
      context.fillStyle = colors.accent;
      context.fillRect(inset, 61, 53, 5);
      const afterCopy = paintCopy(context, spec, colors, inset, 89, contentWidth, template === "guide" ? 64 : 68);
      const photoTop = Math.max(275, afterCopy + 37);
      if (image && second) {
        const gap = 20;
        const tileWidth = (contentWidth - gap) / 2;
        photo(context, image, colors, inset, photoTop, tileWidth, contentBottom - photoTop);
        photo(context, second, colors, inset + tileWidth + gap, photoTop, tileWidth, contentBottom - photoTop);
      } else {
        photo(context, image, colors, inset, photoTop, contentWidth, contentBottom - photoTop);
      }
    }
    context.fillStyle = colors.muted;
    context.font = `500 22px ${font}`;
    context.textAlign = "right";
    if (background) {
      // Photo-first layouts reserve a line below the photo because copy can run to the bottom edge.
      context.fillText("AI 生成背景", width - inset, photoFirst ? 733 : 1152);
    }
    if (spec.demo) context.fillText("示例素材", width - inset, 1152);
  }

  async function render(canvas, spec) {
    const token = {};
    currentRender.set(canvas, token);
    const normalized = {
      ...spec,
      title: String(spec.title || "").replace(/\s+/g, " ").trim() || "标题位置",
      subtitle: String(spec.subtitle || "").replace(/\s+/g, " ").trim()
    };
    let photos;
    try {
      const useSecond = ["compare", "sequence", "detail"].includes(spec.template) && spec.secondImageURL !== spec.imageURL;
      photos = await Promise.all([
        loadImage(spec.imageURL),
        loadImage(useSecond ? spec.secondImageURL : ""),
        loadImage(spec.backgroundURL).catch(() => { throw new Error("背景暂时无法预览，可以移除背景后继续。"); })
      ]);
    } catch (error) {
      if (currentRender.get(canvas) !== token) return false;
      throw error;
    }
    if (currentRender.get(canvas) !== token) return false;
    const buffer = canvas.ownerDocument.createElement("canvas");
    buffer.width = width;
    buffer.height = height;
    paintPoster(buffer.getContext("2d"), normalized, ...photos);
    canvas.width = width;
    canvas.height = height;
    canvas.getContext("2d").drawImage(buffer, 0, 0);
    return true;
  }

  window.GraphicRenderer = { render };
})();
