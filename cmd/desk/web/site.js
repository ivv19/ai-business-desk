"use strict";

const form = document.getElementById("public-intake");

if (form) {
  const receipt = document.getElementById("public-receipt");
  const error = document.getElementById("public-error");
  const button = form.querySelector("button[type=submit]");
  const knownSources = new Set(["unknown", "web", "douyin", "xiaohongshu", "wechat", "qq", "referral", "ai", "other", "wechat_video", "search", "invite", "content"]);
  const search = new URLSearchParams(location.search);
  const source = search.get("source");
  let previousBody = "";
  let requestKey;

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (button.disabled) return;
    const values = Object.fromEntries(new FormData(form));
    values.source = knownSources.has(source) ? source : "web";
    values.content_id = (search.get("content_id") || "").slice(0, 120);
    values.origin_ref = "";
    const body = JSON.stringify(values);
    if (body !== previousBody) {
      const bytes = crypto.getRandomValues(new Uint8Array(16));
      requestKey = Array.from(bytes, (value) => value.toString(16).padStart(2, "0")).join("");
      previousBody = body;
    }
    button.disabled = true;
    button.textContent = "提交中…";
    error.hidden = true;
    try {
      const response = await fetch("/api/leads", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ...values, request_key: requestKey })
      });
      const result = await response.json();
      if (!response.ok) throw new Error(result.error || "提交未成功，请稍后重试。");
      form.reset();
      form.hidden = true;
      receipt.hidden = false;
      const title = document.createElement("strong");
      title.textContent = "已收到咨询";
      const detail = document.createElement("p");
      detail.textContent = "经营者会通过你提供的方式核对需求和沟通时间。";
      const code = document.createElement("p");
      code.className = "reference-code";
      code.textContent = "回执号 " + result.id;
      receipt.replaceChildren(title, detail, code);
      receipt.focus();
    } catch (fail) {
      error.textContent = fail instanceof SyntaxError ? "提交未成功，请稍后重试。" : fail.message;
      error.hidden = false;
    } finally {
      button.disabled = false;
      button.textContent = "提交咨询";
    }
  });
}
