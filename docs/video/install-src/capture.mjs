// Takes the screens of one language: node capture.mjs en, node capture.mjs it
// They are real pages: the agent's page from its preview with sample data
// (API_TEST is the test binary, see README.md) and the site's join form.
import { spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import path from "node:path";
import { open } from "./chrome.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const lang = process.argv[2] || "en";
const out = path.join(here, "shots", lang);
const site = path.resolve(here, "../..");
const WIDTH = 1000, LEAST = 540;
mkdirSync(out, { recursive: true });

const started = [];
// One preview of the agent's page in a state; its login link works once.
const preview = (state, port, node) => new Promise((ok, no) => {
  const p = spawn(process.env.API_TEST, ["-test.v", "-test.run", "TestPreview", "-test.timeout", "0"],
    { env: { ...process.env, REDUNDANET_PAGE_PREVIEW: "127.0.0.1:" + port, REDUNDANET_PAGE_STATE: state, REDUNDANET_PAGE_NODE: node || "" }, stdio: ["ignore", "ignore", "pipe"] });
  started.push(p);
  let log = "";
  p.once("exit", () => no(new Error(state + " ended: " + log)));
  p.stderr.on("data", (d) => { log += d; const m = /http:\/\/127\.0\.0\.1:\d+\/login\?t=\w+/.exec(log); if (m) ok(m[0]); });
});
const types = { ".html": "text/html", ".css": "text/css", ".js": "text/javascript", ".json": "application/json", ".svg": "image/svg+xml", ".woff2": "font/woff2" };
const server = createServer((q, a) => {
  try {
    const f = path.join(site, path.normalize(decodeURIComponent(new URL(q.url, "http://x").pathname)));
    a.setHeader("Content-Type", types[path.extname(f)] || "application/octet-stream");
    a.end(readFileSync(f));
  } catch { a.statusCode = 404; a.end(); }
});
await new Promise((ok) => server.listen(0, "127.0.0.1", ok));

const boxes = {};
const CODE = "rn3:pair:AbCdEfGhIjKlMnOpQrStUvWxYz0123456789";
const WORDS = "alpha bravo charlie delta echo foxtrot golf hotel india juliett kilo lima";
try {
  await open(async ({ send, ev, go }) => {
    const size = (h) => send("Emulation.setDeviceMetricsOverride", { width: WIDTH, height: h, deviceScaleFactor: 2, mobile: false });
    await send("Network.enable");
    await send("Network.setExtraHTTPHeaders", { headers: { "Accept-Language": lang } });
    await send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "light" }, { name: "prefers-reduced-motion", value: "reduce" }] });
    // The whole page in one picture, and where the named things are on it.
    // With around, only the part between two of them.
    const shot = async (name, sel, around) => {
      await ev(`document.fonts.ready.then(() => {
        const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
        for (let n; (n = w.nextNode());) n.nodeValue = n.nodeValue.replace(/( · )?3\\.0\\.12\\b/g, "");
        if (document.activeElement) document.activeElement.blur();
        scrollTo(0, 0);
      })`);
      await size(LEAST);
      const h = Math.max(LEAST, await ev("Math.ceil(document.documentElement.scrollHeight)"));
      await size(h);
      await new Promise((ok) => setTimeout(ok, 300));
      boxes[name] = await ev(`(() => { const o = { height: ${h} };
        for (const [k, s] of Object.entries(${JSON.stringify(sel || {})})) {
          const e = document.querySelector(s); if (!e) throw new Error(${JSON.stringify(name)} + ": no " + k);
          const b = e.getBoundingClientRect(); o[k] = { x: b.x, y: b.y + scrollY, width: b.width, height: b.height };
        } return o; })()`);
      const b = boxes[name];
      b.height = Math.min(b.height, around ? h : 1000); // the film shows no more of a page
      const top = around ? Math.round(b[around[0]].y - 190) : 0;
      if (around) { b.height = Math.round(b[around[1]].y + b[around[1]].height + 150) - top; for (const k in sel) b[k].y -= top; }
      const r = await send("Page.captureScreenshot", { format: "png", captureBeyondViewport: true, clip: { x: 0, y: top, width: WIDTH, height: b.height, scale: 1 } });
      writeFileSync(path.join(out, name + ".png"), Buffer.from(r.data, "base64"));
    };
    const click = (s) => go(() => ev(`document.querySelector(${JSON.stringify(s)}).click()`));
    const set = (s, v) => ev(`document.querySelector(${JSON.stringify(s)}).value = ${JSON.stringify(v)}`);

    await size(LEAST);
    await go(await preview("setup", 4481));
    await shot("welcome", { card: "section.card", button: "section.card .btn.primary" });
    await click("section.card .btn.primary");
    await shot("phrase", { words: "ol.words", fields: "form.fields" });
    const list = WORDS.split(" ");
    for (const [i, n] of [2, 7, 11].entries()) await set(`[name=w${i + 1}]`, list[n - 1]);
    await shot("typed", { fields: "form.fields", button: "form.fields .btn.primary" });

    await go(await preview("waiting", 4482));
    await click('nav a[href$="network"]');
    const pair = 'form[action$="device-pair"]';
    const parts = { code: "[name=code]", phrase: "[name=phrase]", storage: "label:has([name=storage])", withkey: "label:has([name=withkey])", button: pair + " .btn.primary", form: pair, nav: 'nav a[href$="network"]' };
    await shot("pair", parts);
    await set("[name=code]", CODE); await shot("pair-code", parts);
    await set("[name=phrase]", WORDS); await shot("pair-words", parts);
    await ev(`document.querySelector("[name=storage]").checked = true`); await shot("pair-disk", parts);
    await click(pair + " .btn.primary");
    await shot("paired", { flash: ".flash-ok", nav: 'nav a[href$="network"]' });
    await click("nav a");
    await shot("waiting", { notice: '#issues > :first-child', button: 'a[href*="join.html"]', network: 'nav a[href$="network"]' });

    // The same, with a Raspberry Pi: it goes by the name its image gives it.
    await go(await preview("waiting", 4485, "redundanet"));
    await click('nav a[href$="network"]');
    await set("[name=code]", CODE); await set("[name=phrase]", WORDS);
    await ev(`document.querySelector("[name=storage]").checked = true`);
    await click(pair + " .btn.primary");
    await shot("paired-pi", { flash: ".flash-ok" });

    await go(await preview("joined", 4483));
    await shot("joined", { button: 'a.btn.primary[href="backups"]' });
    await click('a.btn.primary[href="backups"]');
    await set("[name=name]", lang === "it" ? "documenti" : "documents");
    await set("[name=folder]", "/Users/alex/Documents");
    await shot("folder", { form: 'form[action$="backup-add"]', button: 'form[action$="backup-add"] .btn.primary' });
    await go(await preview("settled", 4484));
    await shot("settled", { title: "h1", test: ".tile:nth-of-type(2)" });

    for (const [film, node] of [["", "my-server"], ["-pi", "redundanet"]]) {
      const q = new URLSearchParams({ key: "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst", device: "tsrqponmlkjihgfedcba765432zyxwvutsrqponmlkjihgfedcba", devicename: node, lang });
      await go(`http://127.0.0.1:${server.address().port}/join.html?${q}`);
      await new Promise((ok) => setTimeout(ok, 800));
      const form = { name: "#memberName", key: "#memberKey", gb: "#contributionGb", device: "#deviceKey", devname: "#deviceName", terms: "label:has(#acceptTerms), #acceptTerms", submit: "button.submit-btn" };
      await shot("form" + film, form, ["name", "submit"]);
      await set("#memberName", "alex"); await shot("form" + film + "-name", form, ["name", "submit"]);
      await set("#contributionGb", "500"); await shot("form" + film + "-disk", form, ["name", "submit"]);
      await ev(`document.getElementById("acceptTerms").checked = true`); await shot("form" + film + "-terms", form, ["name", "submit"]);
    }
  });
  writeFileSync(path.join(out, "boxes.js"), "window.BOXES = " + JSON.stringify(boxes, null, 1) + ";\n");
} finally {
  for (const p of started) p.removeAllListeners("exit"), p.kill();
  server.close();
}
