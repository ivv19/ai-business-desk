"use strict";

(() => {
  const encoder = new TextEncoder();
  const crcTable = Uint32Array.from({ length: 256 }, (_, value) => {
    for (let bit = 0; bit < 8; bit++) value = (value >>> 1) ^ (value & 1 ? 0xedb88320 : 0);
    return value;
  });

  function checksum(bytes) {
    let crc = 0xffffffff;
    for (const byte of bytes) crc = (crc >>> 8) ^ crcTable[(crc ^ byte) & 255];
    return (crc ^ 0xffffffff) >>> 0;
  }

  function header(length, signature) {
    const view = new DataView(new ArrayBuffer(length));
    view.setUint32(0, signature, true);
    return view;
  }

  async function bundle(files) {
    const entries = [];
    const directory = [];
    let cursor = 0;
    let directorySize = 0;
    for (const { name, blob } of files) {
      const filename = encoder.encode(name);
      const bytes = new Uint8Array(await blob.arrayBuffer());
      const crc = checksum(bytes);
      const entry = header(30, 0x04034b50);
      entry.setUint16(4, 20, true);
      entry.setUint16(6, 0x0800, true);
      entry.setUint16(12, 0x5821, true);
      entry.setUint32(14, crc, true);
      entry.setUint32(18, bytes.length, true);
      entry.setUint32(22, bytes.length, true);
      entry.setUint16(26, filename.length, true);
      entries.push(entry.buffer, filename, bytes);

      const record = header(46, 0x02014b50);
      record.setUint16(4, 20, true);
      record.setUint16(6, 20, true);
      record.setUint16(8, 0x0800, true);
      record.setUint16(14, 0x5821, true);
      record.setUint32(16, crc, true);
      record.setUint32(20, bytes.length, true);
      record.setUint32(24, bytes.length, true);
      record.setUint16(28, filename.length, true);
      record.setUint32(42, cursor, true);
      directory.push(record.buffer, filename);
      directorySize += 46 + filename.length;
      cursor += 30 + filename.length + bytes.length;
    }
    const end = header(22, 0x06054b50);
    end.setUint16(8, files.length, true);
    end.setUint16(10, files.length, true);
    end.setUint32(12, directorySize, true);
    end.setUint32(16, cursor, true);
    return new Blob([...entries, ...directory, end.buffer], { type: "application/zip" });
  }

  function png(canvas) {
    return new Promise((resolve, reject) => canvas.toBlob((blob) => {
      if (blob) resolve(blob);
      else reject(new Error("这页还没有可下载的图片。"));
    }, "image/png"));
  }

  async function snapshotPages(blob, document) {
    const pictures = [];
    if (blob.type === "image/png") pictures.push(blob);
    else if (blob.type === "application/zip") {
      const bytes = await blob.arrayBuffer();
      const view = new DataView(bytes);
      const decoder = new TextDecoder();
      let offset = 0;
      while (offset + 30 <= view.byteLength && view.getUint32(offset, true) === 0x04034b50) {
        const flag = view.getUint16(offset + 6, true);
        const method = view.getUint16(offset + 8, true);
        const size = view.getUint32(offset + 18, true);
        const nameLength = view.getUint16(offset + 26, true);
        const extraLength = view.getUint16(offset + 28, true);
        const start = offset + 30 + nameLength + extraLength;
        const end = start + size;
        if (method !== 0 || flag & 8 || end > view.byteLength || size === 0) return [];
        const name = decoder.decode(new Uint8Array(bytes, offset + 30, nameLength));
        if (name.endsWith(".png")) pictures.push(blob.slice(start, end, "image/png"));
        if (pictures.length > 4) return [];
        offset = end;
      }
    }
    return Promise.all(pictures.map(async (picture) => {
      const bitmap = await createImageBitmap(picture);
      try {
        const page = document.createElement("canvas");
        page.width = bitmap.width;
        page.height = bitmap.height;
        page.getContext("2d").drawImage(bitmap, 0, 0);
        return page;
      } finally {
        bitmap.close();
      }
    }));
  }

  function download(blob, filename) {
    const link = document.createElement("a");
    const url = URL.createObjectURL(blob);
    link.href = url;
    link.download = filename;
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 30000);
  }

  window.GraphicExport = { bundle, png, snapshotPages, download };
})();
