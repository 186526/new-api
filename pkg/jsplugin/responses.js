"use strict";

utils.responses = (() => {
  function trimmed(value) {
    return String(value || "").trim();
  }

  function input(req) {
    const texts = [];
    const images = [];
    const items = typeof req.input === "string" ? [req.input] : req.input;
    if (!Array.isArray(items)) return { prompt: "", images };
    for (const item of items) {
      if (typeof item === "string") {
        texts.push(item);
        continue;
      }
      if (!item || typeof item !== "object" || Array.isArray(item)) continue;
      const content = item.content === undefined ? item : item.content;
      for (const part of Array.isArray(content) ? content : [content]) {
        if (typeof part === "string") {
          texts.push(part);
          continue;
        }
        if (!part || typeof part !== "object" || Array.isArray(part)) continue;
        if (["input_text", "text"].includes(part.type) && typeof part.text === "string") texts.push(part.text);
        if (["input_image", "image_url"].includes(part.type)) {
          const source = part.image_url;
          const image = trimmed(source && typeof source === "object" ? source.url : source);
          if (image) images.push(image);
        }
      }
    }
    return { prompt: texts.filter(trimmed).join("\n"), images };
  }

  function videoText(ctx) {
    const artifact = ctx && ctx.artifacts && ctx.artifacts.video;
    const url = trimmed(artifact && artifact.url);
    if (!url) throw new Error("video artifact is unavailable");
    const escaped = url.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
    return '<video controls src="' + escaped + '"></video>';
  }

  return Object.freeze({ input, videoText });
})();
