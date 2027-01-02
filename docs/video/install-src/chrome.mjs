// The Chrome installed on the machine, driven over its own debugging port:
// nothing to install. open(fn) gives fn a page with send (a command of the
// protocol), ev (an expression, its value back) and go (to an address).
import { spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

export async function open(fn) {
  const profile = mkdtempSync(path.join(tmpdir(), "film-"));
  const chrome = spawn(process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    ["--headless=new", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "--hide-scrollbars", "about:blank"], { stdio: ["ignore", "ignore", "pipe"] });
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
    let id = 0, loaded = () => {};
    ws.onmessage = (e) => {
      const m = JSON.parse(e.data);
      if (m.method === "Page.loadEventFired") loaded();
      if (waiting.has(m.id)) { waiting.get(m.id)(m); waiting.delete(m.id); }
    };
    const send = (method, params = {}) => new Promise((ok, no) => {
      waiting.set(++id, (m) => (m.error ? no(new Error(m.error.message)) : ok(m.result)));
      ws.send(JSON.stringify({ id, method, params }));
    });
    const ev = async (expression) => {
      const r = await send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true });
      if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
      return r.result.value;
    };
    // What fn does, then the page it leads to.
    const go = async (what) => {
      const done = new Promise((ok) => { loaded = ok; });
      if (typeof what === "string") await send("Page.navigate", { url: what }); else await what();
      await done;
    };
    await send("Page.enable");
    await fn({ send, ev, go });
    ws.close();
  } finally {
    chrome.kill();
    await exited;
    rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  }
}
