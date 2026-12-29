// Checks that every data-i18n key in docs/**/*.html exists in every dictionary here, that all dictionaries share one key set, that no value has an em or en dash, and that every page takes the one stylesheet, menu and footer and no font from another site: `node docs/i18n/check.js`.
"use strict";
const fs = require("fs");
const path = require("path");

const docs = path.join(__dirname, "..");
const langs = ["it", "es", "fr", "de", "pt", "zh", "ja", "ko", "ru"];
const skip = /^(talk|redundanet3|linuxday[a-z0-9]*|overcode26|walkthrough|fosdem27)\.html$/;

function pages(dir) {
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = path.join(dir, e.name);
    if (e.isDirectory()) return e.name === "i18n" ? [] : pages(p);
    return e.name.endsWith(".html") && !skip.test(e.name) ? [p] : [];
  });
}

// The menu and the footer are the same text on every page, so that a link
// added to one is added to all.
function part(raw, open, close) {
  const a = raw.indexOf(open);
  const b = raw.indexOf(close, a);
  return a < 0 || b < 0 ? null : raw.slice(a, b + close.length);
}

let ok = true;
const used = new Set();
const files = pages(docs);
let menu = null;
let footer = null;
for (const p of files) {
  const raw = fs.readFileSync(p, "utf8");
  const name = path.relative(docs, p);
  for (const m of raw.matchAll(/data-i18n(?:-placeholder|-title)?="([^"]+)"/g)) used.add(m[1]);
  const faults = [];
  // The films' sources under video/ are what the films are rendered from, not pages of the site.
  if (name.split(path.sep)[0] === "video") continue;
  if (!raw.includes('<link rel="stylesheet" href="/site.css">')) faults.push("does not take /site.css");
  if (!raw.includes('<script src="/site.js" defer></script>')) faults.push("does not take /site.js");
  if (/fonts\.(googleapis|gstatic)\.com/.test(raw)) faults.push("takes a font from another site");
  if (!/<main[ >]/.test(raw) || !raw.includes('id="main"')) faults.push("has no main with the id the skip link names");
  if (!raw.includes('property="og:image"')) faults.push("has no preview image");
  const m = part(raw, '<nav class="site-nav"', "</nav>");
  const f = part(raw, "<footer>", "</footer>");
  if (!m) faults.push("has no menu");
  else if (menu === null) menu = m;
  else if (m !== menu) faults.push("has a menu that differs from the first page's");
  if (!f) faults.push("has no footer");
  else if (footer === null) footer = f;
  else if (f !== footer) faults.push("has a footer that differs from the first page's");
  for (const fault of faults) {
    ok = false;
    console.log(`${name}: ${fault}`);
  }
}

let ref = null;
for (const lang of langs) {
  const d = JSON.parse(fs.readFileSync(path.join(__dirname, lang + ".json"), "utf8"));
  const keys = new Set(Object.keys(d));
  const missing = [...used].filter((k) => !keys.has(k));
  const unused = [...keys].filter((k) => !used.has(k));
  const dashes = [...keys].filter((k) => /[–—]/.test(d[k]));
  const empty = [...keys].filter((k) => typeof d[k] !== "string" || !d[k].trim());
  for (const [name, list] of [["missing", missing], ["unused", unused], ["dashes", dashes], ["empty", empty]]) {
    if (list.length) {
      ok = false;
      console.log(`${lang}: ${name} ${list.length}: ${list.slice(0, 10).join(", ")}`);
    }
  }
  if (ref && (keys.size !== ref.size || [...keys].some((k) => !ref.has(k)))) {
    ok = false;
    console.log(`${lang}: key set differs from ${langs[0]}`);
  }
  ref = ref || keys;
  console.log(`${lang}: ${keys.size} keys`);
}
console.log(`${used.size} keys used across ${files.length} pages; ${ok ? "OK" : "PROBLEMS"}`);
process.exit(ok ? 0 : 1);
