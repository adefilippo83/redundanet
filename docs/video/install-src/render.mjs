// Renders the film to PNG frames with the Chrome on this machine.
//   node render.mjs frames            every frame at 30 a second, and the captions
//   node render.mjs stills 2 7 12     single stills at those seconds
// FILM_LANG=it takes the words, the voice's timing and the screens of Italian,
// FILM=pi makes the film of a computer and a Raspberry Pi, FILM=alone that of
// a server alone.
import { mkdirSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import path from "node:path";
import { open } from "./chrome.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const lang = process.env.FILM_LANG || "en";
const name = process.env.FILM || "";
const [mode, ...rest] = process.argv.slice(2);
const FPS = 30;
const out = path.join(here, (mode === "stills" ? "stills-" : "frames-") + (name && name + "-") + lang);
mkdirSync(out, { recursive: true });

// Over http: a canvas that drew a picture of a file: address cannot be read.
const site = path.resolve(here, "../..");
const types = { ".html": "text/html", ".js": "text/javascript", ".png": "image/png", ".woff2": "font/woff2" };
const server = createServer((q, a) => {
  try {
    const f = path.join(site, path.normalize(decodeURIComponent(new URL(q.url, "http://x").pathname)));
    a.setHeader("Content-Type", types[path.extname(f)] || "application/octet-stream");
    a.end(readFileSync(f));
  } catch { a.statusCode = 404; a.end(); }
});
await new Promise((ok) => server.listen(0, "127.0.0.1", ok));

try {
  await open(async ({ ev, go }) => {
    await go(`http://127.0.0.1:${server.address().port}/video/install-src/index.html?still&lang=${lang}${name && "&film=" + name}`);
    await ev("window.ready");
    const fonts = await ev(`Promise.all(["500 46px Inter", "600 46px Inter", "700 46px Inter", "400 32px 'JetBrains Mono'", "700 32px 'JetBrains Mono'"].map((f) => document.fonts.load(f))).then((a) => a.every((x) => x.length))`);
    if (!fonts) throw new Error("the site's fonts did not load");
    const duration = await ev("window.DURATION");
    const shot = async (t, file) => writeFileSync(path.join(out, file),
      Buffer.from((await ev(`window.seek(${t}), document.getElementById("c").toDataURL("image/png")`)).split(",")[1], "base64"));
    if (mode === "stills") {
      for (const s of rest) await shot(parseFloat(s), `t${s.padStart(5, "0")}.png`);
    } else {
      for (let i = 0; i < Math.round(duration * FPS); i++) await shot(i / FPS, `f${String(i).padStart(4, "0")}.png`);
      writeFileSync(path.join(here, `../how-to-install${name && "-" + name}.${lang}.vtt`), await ev("window.VTT"));
    }
  });
} finally {
  server.close();
}
