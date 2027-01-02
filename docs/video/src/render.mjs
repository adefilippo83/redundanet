// Renders the film to PNG frames with the Chrome on this machine. Nothing to
// install: it speaks to Chrome over its own debugging port.
//   node render.mjs frames            every frame at 30 a second
//   node render.mjs stills 2 7 12     single stills at those seconds
// FILM_LANG=it takes the words of strings.it.js; STORY=1 is the tall layout,
// 1080 by 1920. Frames go to frames/, or frames-it/, frames-story/.
// CHROME names another Chrome than the one below.
import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { fileURLToPath, pathToFileURL } from "node:url";
import path from "node:path";

const here = path.dirname(fileURLToPath(import.meta.url));
const lang = process.env.FILM_LANG || "en";
const story = !!process.env.STORY;
const [mode, ...rest] = process.argv.slice(2);
const FPS = 30;
const suffix = (lang === "en" ? "" : "-" + lang) + (story ? "-story" : "");
const out = path.join(here, (mode === "stills" ? "stills" : "frames") + suffix);

const profile = mkdtempSync(path.join(tmpdir(), "film-"));
const chrome = spawn(process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  ["--headless=new", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "about:blank"], { stdio: ["ignore", "ignore", "pipe"] });
const exited = new Promise((ok) => chrome.once("exit", ok));

try {
  const browser = await new Promise((ok, no) => {
    let log = "";
    chrome.once("error", no);
    chrome.once("exit", () => no(new Error("Chrome ended: " + log)));
    chrome.stderr.on("data", (d) => { log += d; const m = /DevTools listening on (ws:\S+)/.exec(log); if (m) ok(m[1]); });
  });
  const tabs = await (await fetch(`http://${new URL(browser).host}/json`)).json();
  const ws = new WebSocket(tabs.find((t) => t.type === "page").webSocketDebuggerUrl);
  await new Promise((ok, no) => { ws.onopen = ok; ws.onerror = no; });
  const waiting = new Map();
  const loaded = new Promise((ok) => {
    ws.onmessage = (e) => {
      const m = JSON.parse(e.data);
      if (m.method === "Page.loadEventFired") ok();
      if (waiting.has(m.id)) { waiting.get(m.id)(m); waiting.delete(m.id); }
    };
  });
  let id = 0;
  const send = (method, params = {}) => new Promise((ok, no) => {
    waiting.set(++id, (m) => (m.error ? no(new Error(m.error.message)) : ok(m.result)));
    ws.send(JSON.stringify({ id, method, params }));
  });
  const ev = async (expression) => {
    const r = await send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
    return r.result.value;
  };

  await send("Page.enable");
  await send("Page.navigate", { url: pathToFileURL(path.join(here, "index.html")).href + `?still&lang=${lang}` + (story ? "&story" : "") });
  await loaded;
  const fonts = await ev(`Promise.all([400, 500, 600, 700].map((w) => document.fonts.load(w + " 46px Inter", JSON.stringify(STRINGS)))).then((a) => a.flat().length)`);
  if (!fonts) throw new Error("the site's font did not load");
  const duration = await ev("window.DURATION");

  const shot = async (t, file) => writeFileSync(path.join(out, file),
    Buffer.from((await ev(`window.seek(${t}), document.getElementById("c").toDataURL("image/png")`)).split(",")[1], "base64"));
  mkdirSync(out, { recursive: true });
  if (mode === "stills") {
    for (const s of rest) await shot(parseFloat(s), `t${s.padStart(4, "0")}.png`);
  } else {
    for (let i = 0; i < Math.round(duration * FPS); i++) await shot(i / FPS, `f${String(i).padStart(4, "0")}.png`);
  }
  ws.close();
} finally {
  chrome.kill();
  await exited;
  rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
}
