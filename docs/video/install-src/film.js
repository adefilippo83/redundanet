// The how-to film is one function of time: draw(t) paints second t of it.
// The page plays it live; the renderer calls window.seek(t) for each frame.
// When things happen comes from the recording: K.NAME is the second of the
// film at which the voice says what the cue NAME of the strings stands for.
// The screens of the agent's page and of the join form are real screenshots
// (shots/), taken from the page's preview with sample data.
(function () {
  "use strict";
  const S = window.STRINGS, L = S.labels;
  // One file draws three films: a computer with a Linux server, a computer
  // with a Raspberry Pi, which has one step more, and a server alone.
  const PI = S.film === "pi", ALONE = S.film === "alone", STEPS = PI ? 6 : ALONE ? 3 : 5;
  // A second of the recording, in the film: the silences added before it.
  const film = (at) => S.holds.reduce((t, [from, more]) => t + (from <= at ? more : 0), at);
  const K = {};
  for (const k in S.cues) K[k] = film(S.cues[k]);
  // The steps the films share, pairing and the join request, by their number.
  K.pair = PI ? K.step5 : K.step4; K.join = PI ? K.step6 : ALONE ? K.step3 : K.step5;
  const DURATION = film(S.recording) + 3.4;
  // The logo's mark, 288.65 by 280.8.
  const MARK = new Path2D("M144.52 16.48L166.82 99.13C173.9 125.38 172.42 146.56 162.03 167.65C171.27 165.78 177.43 163.67 185.87 159.49C192.36 138.04 192.36 119.37 185.87 94.85L166.08 20.14C161.79 3.94 157.98 0 146.61 0C130.73 0 127.95 2.34 123.18 19.72L104.08 89.32L123.29 91.88ZM15.97 108.15L92.15 113.26C128.94 115.72 145.43 121.61 165.4 139.43C166.62 130.79 166.53 123.52 165.1 114.49C146.26 101.52 129.65 96.53 96.93 94.03L33.19 89.16C11.53 87.51 8.68 88.87 2.73 103.66C-2.67 117.07 -0.98 120.67 16.22 132.35L73.42 171.23L81.31 153.01ZM273.4 107.9L204.4 154.36C180.61 170.38 159.37 176.52 134.84 174.47C139.34 182.15 144.27 188.43 150.19 194.02C174.12 192.91 192.08 186.48 215.84 170.52L275.78 130.27C289.37 121.15 291.21 116.13 285.86 102.85C280.31 89.09 276.73 87.3 257.73 88.81L190.88 94.1L194.77 113.12ZM151.53 100.67L163.66 107.16L161.64 98.29ZM108.27 120.01L98.99 118.73L98.38 128.44ZM64.18 262.94L97.78 176.55C106.5 154.13 119.59 138.79 139.31 127.86C130.28 124.15 125.45 122.78 115.37 121.07C98.23 133.43 88.46 146.77 79 170.71L46.38 253.29C42.58 262.92 45.29 268.78 56.93 276.03C67.94 282.89 72.2 282.3 84.35 272.23L140.57 225.59L126.09 212.17ZM194.93 142.31L192.33 156.16L200.67 150.93ZM225.47 263.42L156.21 206.56C136.38 190.28 125.16 172.65 119.88 149.46C113.98 155.83 109.54 162.62 105.99 170.73C113.86 191.38 124.47 205.44 145.14 222.63L202.65 270.44C217.91 283.12 222.64 283.73 234.7 274.59C244.56 267.1 245.99 262.12 241.53 250.82L213.04 178.67L196.02 187.97ZM108.52 188.93L103.01 176.84L99.49 185.69ZM168.98 197.13L155.02 199.08L161.88 205.16Z M157.12 159.86L151.53 154.38C154.16 151.29 154.83 149.84 154.83 147.23C154.83 143.13 151.5 139.95 147.21 139.95L133.61 139.95L133.61 159.86L137.69 159.86L137.69 144.09L147.17 144.09C149.56 144.09 150.67 145.1 150.67 147.29C150.67 149.92 149.41 150.84 145.84 150.84L139.43 150.84L139.43 154.95L146.49 154.95L151.43 159.86Z");
  const cv = document.getElementById("c");
  const g = cv.getContext("2d");
  const C = {
    bg: "#0f172a", card: "#1e293b", sunk: "#0b1120", line: "#334155", fg: "#f8fafc", muted: "#94a3b8",
    pri: "#028085", priD: "#026669", priL: "#6cd7da", mark: "#1bb6bb", ok: "#22c55e", okD: "#15803d", bad: "#ef4444", amber: "#f59e0b",
  };
  const FONT = "Inter, -apple-system, BlinkMacSystemFont, sans-serif";
  const MONO = "'JetBrains Mono', Menlo, monospace";

  const clamp = (x) => Math.max(0, Math.min(1, x));
  const seg = (t, a, b) => clamp((t - a) / (b - a));
  const ease = (x) => (x < 0.5 ? 4 * x * x * x : 1 - Math.pow(-2 * x + 2, 3) / 2);
  const e = (t, a, b) => ease(seg(t, a, b));
  const lerp = (a, b, x) => a + (b - a) * x;
  const pop = (x) => (x <= 0 ? 0 : x >= 1 ? 1 : 1 + 2.2 * Math.pow(x - 1, 3) + 1.2 * Math.pow(x - 1, 2));
  const win = (t, a, b, f) => Math.min(seg(t, a, a + (f || 0.4)), 1 - seg(t, b - (f || 0.4), b));

  function rr(x, y, w, h, r) { g.beginPath(); g.roundRect(x, y, w, h, r); }
  function fill(c) { g.fillStyle = c; g.fill(); }
  function stroke(c, w) { g.strokeStyle = c; g.lineWidth = w; g.stroke(); }
  function at(alpha, fn) {
    if (alpha <= 0.003) return;
    g.save(); g.globalAlpha *= clamp(alpha); fn(); g.restore();
  }
  function text(s, x, y, size, weight, color, align, font) {
    g.font = `${weight} ${size}px ${font || FONT}`;
    g.textAlign = align || "center"; g.textBaseline = "middle"; g.fillStyle = color;
    g.fillText(s, x, y);
  }
  function width(s, size, weight, font) { g.font = `${weight} ${size}px ${font || FONT}`; return g.measureText(s).width; }

  // The real screens.
  const SHOTS = {};
  const BOX = window.BOXES || {};
  const names = Object.keys(BOX);
  window.ready = Promise.all(names.map((n) => new Promise((res) => {
    const im = new Image(); im.onload = res; im.onerror = res; im.src = `shots/${window.FILM_LANG}/${n}.png`; SHOTS[n] = im;
  }))).then(() => (document.fonts ? document.fonts.ready : null));

  // ---- pieces of the picture -------------------------------------------

  function pill(s, x, y, color, alpha, align) {
    at(alpha, () => {
      const w = width(s, 30, 600) + 56;
      const x0 = align === "right" ? x - w : align === "center" ? x - w / 2 : x;
      rr(x0, y - 27, w, 54, 27); fill(color);
      text(s, x0 + w / 2, y + 1, 30, 600, C.fg);
    });
  }

  function topBar(step, where, alpha) {
    at(alpha, () => {
      if (step) {
        text(step > STEPS ? L.done : `${L.step} ${step} ${L.of} ${STEPS}`, 70, 58, 34, 700, C.fg, "left");
        for (let i = 1; i <= STEPS; i++) {
          rr(320 + (i - 1) * 62, 50, 48, 14, 7); fill(i < step ? C.ok : i === step ? C.pri : C.line);
        }
      }
      if (where === "laptop") pill(L.onLaptop, 1850, 58, C.priD, 1, "right");
      if (where === "any") pill(L.onAny, 1850, 58, C.priD, 1, "right");
      if (where === "server") pill(L.onServer, 1850, 58, C.okD, 1, "right");
    });
  }

  function laptopIcon(x, y, s, alpha) {
    at(alpha, () => {
      g.save(); g.translate(x, y); g.scale(s, s);
      rr(-95, -70, 190, 124, 12); fill(C.card); stroke(C.priL, 5);
      g.beginPath(); g.moveTo(-122, 64); g.lineTo(122, 64); g.lineTo(108, 84); g.lineTo(-108, 84); g.closePath(); fill(C.card); stroke(C.priL, 5);
      g.restore();
    });
  }
  function paperIcon(x, y, s, alpha, lines) {
    at(alpha, () => {
      g.save(); g.translate(x, y); g.scale(s, s);
      rr(-70, -92, 140, 184, 8); fill("#f1f5f9");
      g.lineCap = "round";
      const n = lines === undefined ? 5 : lines;
      for (let i = 0; i < 6; i++) {
        const k = clamp(n - i);
        if (k <= 0) continue;
        g.beginPath(); g.moveTo(-46, -58 + i * 24); g.lineTo(-46 + (i % 2 ? 74 : 92) * k, -58 + i * 24); stroke("#475569", 6);
      }
      g.restore();
    });
  }
  function accountIcon(x, y, s, alpha) {
    at(alpha, () => {
      g.save(); g.translate(x, y); g.scale(s, s);
      g.beginPath(); g.arc(0, 0, 88, 0, 7); fill(C.card); stroke(C.priL, 5);
      g.beginPath(); g.arc(0, -22, 30, 0, 7); fill(C.priL);
      g.beginPath(); g.arc(0, 78, 56, Math.PI * 1.1, Math.PI * 1.9); g.closePath(); fill(C.priL);
      g.restore();
    });
  }
  function serverIcon(x, y, s, alpha) {
    at(alpha, () => {
      g.save(); g.translate(x, y); g.scale(s, s);
      for (let i = 0; i < 2; i++) {
        const yy = -74 + i * 78;
        rr(-110, yy, 220, 66, 12); fill(C.card); stroke("#86efac", 5);
        g.beginPath(); g.arc(78, yy + 33, 8, 0, 7); fill(C.ok);
        g.lineCap = "round"; g.beginPath(); g.moveTo(-80, yy + 33); g.lineTo(-10, yy + 33); stroke(C.line, 8);
      }
      g.restore();
    });
  }
  // A Raspberry Pi in its case, its light on with live; the SD card goes in
  // from the left and the cable from the right, as far as card and cable say.
  function piIcon(x, y, s, alpha, live, card, cable) {
    at(alpha, () => {
      g.save(); g.translate(x, y); g.scale(s, s);
      if (card) { const d = lerp(-130, 0, card); rr(-150 + d, -14, 74, 52, 6); fill("#f1f5f9"); text("SD", -131 + d, 13, 22, 700, "#475569"); }
      if (cable) { const d = lerp(130, 0, cable); rr(96 + d, -6, 54, 36, 6); fill(C.priL); g.lineCap = "round"; g.beginPath(); g.moveTo(150 + d, 12); g.lineTo(330, 12); stroke(C.priL, 12); }
      rr(-110, -62, 220, 124, 16); fill(C.card); stroke("#86efac", 5);
      rr(-34, -32, 60, 60, 8); fill(C.line);
      for (let i = 0; i < 8; i++) { g.beginPath(); g.arc(-70 + i * 20, -47, 4, 0, 7); fill(C.muted); }
      g.beginPath(); g.arc(-84, 42, 7, 0, 7); fill(live ? C.ok : C.line);
      g.restore();
    });
  }
  function diskIcon(x, y, s, alpha) {
    at(alpha, () => {
      g.save(); g.translate(x, y); g.scale(s, s);
      rr(-70, -92, 140, 184, 14); fill(C.card); stroke(C.amber, 5);
      g.beginPath(); g.arc(0, -20, 46, 0, 7); stroke(C.line, 8);
      g.beginPath(); g.arc(0, -20, 9, 0, 7); fill(C.amber);
      g.beginPath(); g.arc(44, 66, 7, 0, 7); fill(C.ok);
      g.restore();
    });
  }
  function check(x, y, s, alpha) {
    at(alpha, () => {
      g.beginPath(); g.arc(x, y, 30 * s, 0, 7); fill(C.ok);
      g.lineCap = "round"; g.lineJoin = "round";
      g.beginPath(); g.moveTo(x - 13 * s, y + 1 * s); g.lineTo(x - 3 * s, y + 11 * s); g.lineTo(x + 14 * s, y - 9 * s);
      stroke(C.fg, 7 * s);
    });
  }

  // A terminal: rows are { s, color, typed (0 to 1), mark: [from, to] }.
  function terminal(x, y, w, h, title, rows, alpha, size, accent) {
    at(alpha, () => {
      rr(x, y, w, h, 18); fill(C.sunk); stroke(accent || C.line, 3);
      g.save(); rr(x, y, w, 52, [18, 18, 0, 0]); g.clip(); g.fillStyle = C.card; g.fillRect(x, y, w, 52); g.restore();
      ["#ef4444", "#f59e0b", "#22c55e"].forEach((c, i) => { g.beginPath(); g.arc(x + 32 + i * 28, y + 26, 8, 0, 7); fill(c); });
      text(title, x + w / 2, y + 27, 24, 500, C.muted);
      const fs = size || 32, lh = fs * 1.5;
      g.save(); rr(x, y + 52, w, h - 52, 0); g.clip();
      const cw = width("M", fs, 400, MONO);
      let yy = y + 52 + 24 + lh / 2;
      for (const r of rows) {
        if (r.show !== undefined && r.show <= 0) continue;
        const n = r.typed === undefined ? r.s.length : Math.round(r.s.length * clamp(r.typed));
        at(r.show === undefined ? 1 : r.show, () => {
          if (r.mark && n >= r.mark[1] && r.markA > 0) at(r.markA, () => {
            rr(x + 28 + r.mark[0] * cw - 6, yy - lh / 2 + 4, (r.mark[1] - r.mark[0]) * cw + 12, lh - 8, 8); fill("rgba(245,158,11,0.28)"); stroke(C.amber, 3);
          });
          text(r.s.slice(0, n), x + 28, yy, fs, r.bold ? 700 : 400, r.color || C.fg, "left", MONO);
          if (r.cursor) { g.fillStyle = C.fg; g.fillRect(x + 28 + n * cw + 2, yy - fs * 0.55, cw * 0.6, fs * 1.1); }
        });
        yy += lh * (r.gap || 1);
      }
      g.restore();
    });
  }

  // A browser window showing one of the real screens, which are 1000 wide;
  // top is the first row shown, 516 of them fit.
  const FX = 240, FY = 112, FW = 1440, FH = 744, SC = 1.44, CH = 44;
  function windowFrame(address, alpha, dy, inside) {
    at(alpha, () => {
      const y = FY + (dy || 0);
      rr(FX - 3, y - 3, FW + 6, FH + CH + 6, 16); fill(C.line);
      g.save(); rr(FX, y, FW, FH + CH, 14); g.clip();
      g.fillStyle = C.card; g.fillRect(FX, y, FW, CH);
      ["#ef4444", "#f59e0b", "#22c55e"].forEach((c, i) => { g.beginPath(); g.arc(FX + 28 + i * 24, y + CH / 2, 7, 0, 7); fill(c); });
      rr(FX + 330, y + 8, FW - 660, CH - 16, 14); fill(C.sunk);
      text(address, FX + FW / 2, y + CH / 2 + 1, 20, 500, C.muted);
      g.fillStyle = "#f8fafc"; g.fillRect(FX, y + CH, FW, FH);
      rr(FX, y + CH, FW, FH, 0); g.clip();
      inside(y + CH);
      g.restore();
    });
  }
  function browser(shot, address, alpha, top, dy) {
    windowFrame(address, alpha, dy, (y) => {
      const im = SHOTS[shot];
      if (im && im.naturalWidth) g.drawImage(im, FX, y - (top || 0) * SC, FW, im.naturalHeight / 2 * SC);
    });
  }
  // The place on the canvas of a box of a screen.
  function place(shot, key, top) {
    const b = BOX[shot][key];
    return { x: FX + b.x * SC, y: FY + CH + (b.y - (top || 0)) * SC, w: b.width * SC, h: b.height * SC };
  }
  function ring(p, alpha, t, pad) {
    at(alpha, () => {
      const k = pad === undefined ? 10 : pad, pulse = 3 * Math.sin(t * 5);
      rr(p.x - k - pulse, p.y - k - pulse, p.w + 2 * (k + pulse), p.h + 2 * (k + pulse), 14); stroke(C.amber, 6);
    });
  }
  function tag(s, x, y, alpha, align, color) {
    at(alpha, () => {
      const w = width(s, 28, 600) + 36;
      const x0 = align === "right" ? x - w : align === "center" ? x - w / 2 : x;
      rr(x0, y - 24, w, 48, 12); fill(color || C.amber);
      text(s, x0 + w / 2, y + 1, 28, 600, color ? C.fg : "#111827");
    });
  }
  // A pointer that travels to a spot and clicks at time c.
  function pointer(from, to, t, a, c) {
    const k = e(t, a, c - 0.25);
    const x = lerp(from.x, to.x, k), y = lerp(from.y, to.y, k);
    at(win(t, a - 0.2, c + 0.7, 0.2), () => {
      at(win(t, c, c + 0.6, 0.15), () => { g.beginPath(); g.arc(x, y, 14 + 40 * seg(t, c, c + 0.6), 0, 7); stroke(C.amber, 5); });
      g.save(); g.translate(x, y);
      g.beginPath(); g.moveTo(0, 0); g.lineTo(0, 34); g.lineTo(9, 26); g.lineTo(16, 42); g.lineTo(22, 39); g.lineTo(15, 24); g.lineTo(27, 24); g.closePath();
      fill(C.fg); g.lineJoin = "round"; stroke("#0f172a", 3);
      g.restore();
    });
  }
  const mid = (p) => ({ x: p.x + p.w / 2, y: p.y + p.h / 2 });

  function mark(x, y, h, alpha) {
    at(alpha, () => { g.translate(x, y); g.scale(h / 280.8, h / 280.8); g.translate(-144.3, -140.4); g.fillStyle = C.mark; g.fill(MARK, "evenodd"); });
  }

  // The sentences of the narration, split where the strings split them.
  function captions(t) {
    S.captions.forEach((c, i) => {
      const from = film(c.at) - 0.1, next = S.captions[i + 1];
      const to = next ? Math.min(film(next.at) - 0.1, film(c.at) + 9) : film(S.recording);
      at(win(t, from, to, 0.18), () => {
        const n = c.lines.length;
        c.lines.forEach((ln, j) => text(ln, 960, 992 + (j - (n - 1) / 2) * 54, 40, 600, C.fg));
      });
    });
  }

  // ---- the scenes ----------------------------------------------------------

  const AGENT = "127.0.0.1:4470", FORM = "redundanet.com/join";
  const CMD_MAC = "curl -fsSL https://redundanet.com/install.sh | sh";
  const CMD_WIN = "irm https://redundanet.com/install.ps1 | iex";
  const CMD_NODE = "curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node /mnt/storage";
  const CODE = "rn3:pair:AbCdEfGhIjKlMnOpQrStUvWxYz0123456789";
  // The screens that name the storage node are taken with each name.
  const V = PI ? "-pi" : "";

  function intro(t) {
    at(win(t, -1, K.step1 - 0.1, 0.4), () => {
      const up = e(t, K.need - 0.5, K.need + 0.2);
      mark(960, lerp(350, 110, up), lerp(230, 90, up), 1);
      text(L.title, 960, lerp(560, 205, up), lerp(100, 56, up), 700, C.fg);
      at(1 - up * 1.5, () => text(L.subtitle, 960, 665, 46, 500, C.muted));
      const list = 1 - e(t, K.encrypt - 0.4, K.encrypt + 0.1);
      at(list, () => {
        const items = PI
          ? [[laptopIcon, L.laptop, K.need + 0.4], [piIcon, L.pi, K.pi], [diskIcon, L.hdd, K.hdd], [paperIcon, L.paper, K.paper], [accountIcon, L.account, K.account]]
          : ALONE ? [[serverIcon, L.server, K.need + 0.4], [paperIcon, L.paper, K.paper], [accountIcon, L.account, K.account]]
          : [[laptopIcon, L.laptop, K.need + 0.5], [paperIcon, L.paper, K.paper], [accountIcon, L.account, K.account], [serverIcon, L.server, K.share]];
        items.forEach(([icon, label, t0], i) => {
          const x = PI ? 232 + i * 364 : ALONE ? 420 + i * 540 : 300 + i * 440;
          at(seg(t, t0, t0 + 0.3), () => {
            icon(x, 480, 0.95 * lerp(0.8, 1, pop(seg(t, t0, t0 + 0.5))), 1);
            const parts = label.split("|");
            parts.forEach((s, j) => text(s, x, 650 + j * 44, 34, 600, C.fg));
            if (L.optional && icon === serverIcon) tag(L.optional, x, 650 + parts.length * 44 + 20, seg(t, t0 + 0.6, t0 + 1.0), "center", C.okD);
          });
        });
      });
      // The disk of the computer, locked.
      at(seg(t, K.encrypt, K.encrypt + 0.4) * (ALONE ? 1 - seg(t, K.onlyPi - 0.4, K.onlyPi) : 1), () => {
        if (ALONE) serverIcon(560, 520, 2.1, 1); else laptopIcon(560, 530, 2.1, 1);
        const k = pop(seg(t, K.encrypt + 0.6, K.encrypt + 1.2));
        at(seg(t, K.encrypt + 0.6, K.encrypt + 0.8), () => {
          g.save(); g.translate(560, 515); g.scale(k, k);
          g.beginPath(); g.arc(0, -20, 30, Math.PI, 0); g.lineTo(30, 4); g.moveTo(-30, -20); g.lineTo(-30, 4); stroke(C.amber, 12);
          rr(-48, 0, 96, 72, 12); fill(C.amber);
          g.beginPath(); g.arc(0, 30, 9, 0, 7); fill(C.bg); g.fillRect(-4, 32, 8, 20);
          g.restore();
        });
        text(L.encrypt, 960, 400, 42, 700, C.fg, "left");
        L.encryptHow.forEach(([os, name], i) => at(seg(t, K.encrypt + 1.0 + i * 0.5, K.encrypt + 1.3 + i * 0.5), () => {
          text(os, 960, 490 + i * 66, 36, 500, C.muted, "left"); text(name, 1180, 490 + i * 66, 36, 600, C.priL, "left");
        }));
      });
    });
  }

  function step1(t) {
    at(win(t, K.step1 - 0.1, K.step2 - 0.1, 0.4), () => {
      topBar(1, "laptop", 1);
      const away = e(t, K.opens - 0.2, K.opens + 0.6);
      at(1 - away, () => {
        const q = K.line1, line = (s, color, from) => ({ s, color, show: seg(t, from, from + 0.2) });
        const win2 = e(t, K.windows - 0.3, K.windows + 0.3);
        L.openTerminal.forEach((s, i) => at(win(t, K.terminal - 0.6 + i * 0.2, K.windows - 0.2, 0.3), () => text(s, 960, 700 + i * 54, 34, 500, C.muted)));
        terminal(140, 130, 1640, 470, L.macLinux, [
          { s: "$ " + CMD_MAC, typed: seg(t, q, q + 1.3), cursor: t < q + 2.1, bold: true, gap: 1.2 },
          line("linking /usr/local/bin/redundanet to it needs administrator rights (sudo)", C.muted, q + 2.7),
          { s: "Password:", color: C.amber, bold: true, show: seg(t, K.password - 0.3, K.password), gap: 1.6, cursor: t > K.password - 0.1 && t < K.windows - 0.6 },
          line("the agent runs as a service that starts at login", C.muted, K.windows - 0.5),
          line("the page is open in your browser and walks you through the rest", C.ok, K.finish),
        ], 1, 32, C.priL);
        at(win2, () => {
          terminal(140, 640, 1640, 150, L.windows, [{ s: "PS> " + CMD_WIN, typed: seg(t, K.line2, K.line2 + 1.0), cursor: t < K.finish, bold: true }], 1, 32, C.priL);
          tag(L.asAdmin, 960, 850, win(t, K.admin - 0.2, K.opens, 0.3), "center");
        });
        // The password is asked for here and nowhere else.
        ring({ x: 160, y: 313, w: 220, h: 44 }, win(t, K.password - 0.1, K.windows - 0.4, 0.3), t, 4);
      });
      browser("welcome", AGENT, away, 0, lerp(160, 0, away));
    });
  }

  function step2(t) {
    at(win(t, K.step2 - 0.1, K.step3 - 0.1, 0.4), () => {
      topBar(2, "laptop", 1);
      const shown = K.show + 1.5, back = K.back, top = lerp(0, 140, e(t, back - 0.3, back + 0.4));
      const toPhrase = e(t, shown, shown + 0.5), toTyped = e(t, back + 1.2, back + 1.5);
      browser("welcome", AGENT, 1, 0);
      browser("phrase", AGENT, toPhrase, top);
      browser("typed", AGENT, toTyped, top);
      const b = place("welcome", "button");
      ring(place("welcome", "card"), win(t, K.choose, K.show - 0.2, 0.3), t, 6);
      ring(b, win(t, K.show - 0.1, shown, 0.3), t);
      pointer({ x: 1300, y: 760 }, mid(b), t, K.show - 0.2, K.show + 1.0);
      ring(place("phrase", "words", 0), win(t, shown + 0.4, back - 0.4, 0.3), t);
      // The sheet of paper the words go on.
      at(win(t, K.write + 0.6, back - 0.3, 0.5), () => {
        rr(1480, 240, 390, 450, 22); fill(C.card); stroke(C.line, 3);
        paperIcon(1675, 420, 1.25, 1, seg(t, K.write + 0.8, K.only - 0.4) * 6);
        text(L.writeDown, 1675, 610, 32, 600, C.fg);
      });
      tag(L.noReset, 960, 842, win(t, K.only + 0.4, back - 0.3, 0.4), "center", "#b91c1c");
      const c = place("typed", "button", 140);
      ring(place("typed", "fields", 140), win(t, back + 0.5, K.confirm - 0.1, 0.3), t);
      pointer({ x: 1200, y: 800 }, mid(c), t, K.confirm - 0.6, K.confirm + 0.3);
      check(960, 480, 2.4, pop(seg(t, K.confirm + 0.7, K.confirm + 1.2)));
    });
  }

  function step3(t) {
    at(win(t, K.step3 - 0.1, K.step4 - 0.1, 0.4), () => {
      topBar(3, "server", 1);
      at(win(t, K.step3, K.connect - 0.2, 0.4), () => {
        serverIcon(960, 430, 1.5, 1);
        tag(L.skip, 960, 640, seg(t, K.noServer, K.noServer + 0.4), "center");
      });
      const q = K.line3, done = K.code;
      at(seg(t, K.connect - 0.1, K.connect + 0.4), () => {
        terminal(140, 170, 1640, 560, "alex@my-server", [
          { s: "$ " + CMD_NODE, typed: seg(t, q, q + 1.4), cursor: t < done - 1.6, bold: true, mark: [2 + CMD_NODE.length - 12, 2 + CMD_NODE.length], markA: win(t, K.folder, done - 0.9, 0.3), gap: 2.2 },
          { s: "installed redundanet", color: C.muted, show: seg(t, done - 1.2, done - 1.0), gap: 1.6 },
          { s: "  " + CODE, color: C.amber, bold: true, show: seg(t, done - 0.4, done - 0.2), gap: 1.6 },
          { s: "The code is for your eyes until the pairing is done. Waiting...", color: C.muted, show: seg(t, done - 0.4, done - 0.2) },
        ], 1, 32, "#86efac");
      });
      const cw = width("M", 32, 400, MONO);
      tag(L.folder, 168 + (2 + CMD_NODE.length - 6) * cw, 330, win(t, K.folder + 0.2, done - 0.9, 0.3), "center");
      // The code, and the word that says it was taken.
      const r = { x: 168 + 2 * cw, y: 429, w: CODE.length * cw, h: 46 };
      ring(r, win(t, done, K.step4 - 0.2, 0.3), t, 8);
      tag(t < K.copy ? L.code : L.copied, r.x + r.w + 40, r.y + 24, win(t, done, K.step4 - 0.2, 0.3), "left", t < K.copy ? null : C.okD);
    });
  }

  // ---- the two steps of the Raspberry Pi ------------------------------------

  const IMAGE = "redundanet-rpi-VERSION-arm64.img.xz";
  const PROMPT = "redundanet@redundanet:~ $ ";
  const CMD_SSH = "ssh redundanet@redundanet.local";
  const CMD_DISK = "sudo redundanet-install disk /dev/sda";

  // GitHub's page of a release, drawn: the files, the image among them.
  function release(alpha) {
    windowFrame("github.com/adefilippo83/redundanet/releases", alpha, 0, (y) => {
      const x = FX + 120, w = FW - 240, ink = "#1f2937", soft = "#64748b";
      text("Assets", x, y + 70, 38, 700, ink, "left");
      rr(x, y + 120, w, 460, 10); fill("#ffffff"); stroke("#cbd5e1", 2);
      ["redundanet-VERSION-darwin-arm64.tar.gz", "redundanet-VERSION-linux-amd64.tar.gz", IMAGE, IMAGE + ".sha256", "sha256sums.txt"]
        .forEach((f, i) => text(f, x + 36, y + 170 + i * 90, 30, i === 2 ? 700 : 400, i === 2 ? "#0969da" : soft, "left", MONO));
    });
  }
  const ASSET = { x: FX + 136, y: FY + CH + 316, w: 740, h: 68 };

  // Raspberry Pi Imager, drawn, with the words of its own buttons: custom
  // marks the row, picked goes on to the writing, done is how far that is.
  function imager(alpha, custom, picked, done) {
    at(alpha, () => {
      const x = 380, y = 150, w = 1160, h = 660;
      rr(x - 3, y - 3, w + 6, h + 6, 18); fill(C.line);
      rr(x, y, w, h, 16); fill("#ffffff");
      rr(x, y, w, 56, [16, 16, 0, 0]); fill(C.card);
      ["#ef4444", "#f59e0b", "#22c55e"].forEach((c, i) => { g.beginPath(); g.arc(x + 32 + i * 28, y + 28, 8, 0, 7); fill(c); });
      text("Raspberry Pi Imager", x + w / 2, y + 29, 26, 600, C.fg);
      at(1 - picked, () => {
        text(L.chooseOS, x + 60, y + 116, 36, 700, "#1f2937", "left");
        [["Raspberry Pi OS (64-bit)", ""], ["Raspberry Pi OS (other)", ""], [L.custom, L.customText]].forEach(([a, b], i) => {
          const yy = y + 170 + i * 150;
          rr(x + 60, yy, w - 120, 126, 12); fill(i === 2 && custom > 0.5 ? "#e6f6f6" : "#f8fafc"); stroke(i === 2 && custom > 0.5 ? C.pri : "#cbd5e1", 3);
          text(a, x + 100, yy + (b ? 46 : 64), 32, 600, "#1f2937", "left");
          if (b) text(b, x + 100, yy + 90, 26, 400, "#64748b", "left");
        });
      });
      at(picked, () => {
        text(L.writeImage, x + 60, y + 116, 36, 700, "#1f2937", "left");
        [[L.system, IMAGE], [L.storage, L.sdCard]].forEach(([a, b], i) => {
          text(a, x + 60, y + 210 + i * 110, 28, 500, "#64748b", "left");
          text(b, x + 60, y + 254 + i * 110, 32, 600, "#1f2937", "left", i ? FONT : MONO);
        });
        rr(x + 60, y + 470, w - 120, 26, 13); fill("#e2e8f0");
        if (done > 0.01) { rr(x + 60, y + 470, Math.max(26, (w - 120) * done), 26, 13); fill(C.pri); }
        rr(x + w - 260, y + 550, 200, 70, 10); fill(C.pri);
        text(L.writeButton, x + w - 160, y + 586, 30, 600, C.fg);
      });
    });
  }

  function cardStep(t) {
    at(win(t, K.step3 - 0.1, K.step4 - 0.1, 0.4), () => {
      topBar(3, t < K.login + 0.2 ? "laptop" : "server", t < K.put - 0.2 ? 1 : 0);
      if (t >= K.put - 0.2) topBar(3, t < K.code - 0.2 ? (t < K.login ? null : "laptop") : "server", 1);
      at(win(t, K.step3, K.download - 0.1, 0.4), () => piIcon(960, 430, 2.2, 1, false));
      // The image, from the release to the card.
      release(win(t, K.download - 0.1, K.imager - 0.1, 0.35));
      ring(ASSET, win(t, K.download + 0.8, K.imager - 0.2, 0.3), t, 4);
      const picked = e(t, K.image + 0.2, K.image + 0.6);
      imager(win(t, K.imager - 0.1, K.put - 0.1, 0.35), seg(t, K.custom + 0.5, K.custom + 0.6), picked, seg(t, K.burn + 0.8, K.put - 0.3));
      ring({ x: 440, y: 620, w: 1040, h: 126 }, win(t, K.custom, K.image, 0.2), t, 4);
      ring({ x: 1280, y: 700, w: 200, h: 70 }, win(t, K.burn, K.erases - 0.1, 0.2), t, 4);
      pointer({ x: 1100, y: 840 }, { x: 1380, y: 740 }, t, K.burn - 0.1, K.burn + 0.7);
      tag(L.erasesCard, 960, 868, win(t, K.erases, K.put - 0.2, 0.25), "center", "#b91c1c");
      // The card goes in, the cable, and the light comes on.
      at(win(t, K.put - 0.1, K.login - 0.1, 0.35), () => {
        const live = t > K.on + 0.5;
        piIcon(960, 430, 2.4, 1, live, e(t, K.put + 0.3, K.put + 1.1), t > K.cable ? Math.max(0.001, e(t, K.cable, K.cable + 0.9)) : 0);
        at(seg(t, K.minute - 0.1, K.minute + 0.2), () => {
          const k = e(t, K.minute, K.login - 0.2);
          g.beginPath(); g.arc(880, 730, 40, 0, 7); fill(C.card); stroke(C.line, 5);
          g.beginPath(); g.arc(880, 730, 40, -Math.PI / 2, -Math.PI / 2 + k * Math.PI * 2); stroke(C.pri, 9);
          text(L.minute, 945, 732, 38, 600, C.fg, "left");
        });
      });
      // In, over SSH. What the Pi prints is firstboot.sh's own message.
      const inside = e(t, K.code - 0.5, K.code - 0.3), q = K.line4;
      at(seg(t, K.login - 0.1, K.login + 0.3) * (1 - inside), () => {
        terminal(140, 150, 1640, 520, L.terminal, [
          { s: "$ " + CMD_SSH, typed: seg(t, q, q + 0.8), cursor: t < q + 1.0, bold: true, gap: 1.5 },
          { s: "Are you sure you want to continue connecting (yes/no/[fingerprint])? yes", color: C.muted, show: seg(t, q + 1.1, q + 1.2), gap: 2.6 },
          { s: "redundanet@redundanet.local's password:", color: C.amber, bold: true, show: seg(t, K.secret - 0.2, K.secret), cursor: t > K.secret },
        ], 1, 32, C.priL);
        tag(L.sayYes, 1752, 375, win(t, q + 1.3, K.nothing - 0.2, 0.25), "right", C.priD);
        at(win(t, K.secret + 0.5, K.code - 0.4, 0.3), () => {
          text(L.password, 700, 745, 36, 500, C.muted, "right");
          rr(730, 710, 300, 70, 12); fill(C.card); stroke(C.amber, 4);
          text("redundanet", 880, 746, 36, 700, C.fg, "center", MONO);
        });
        tag(L.invisible, 960, 850, win(t, K.nothing, K.code - 0.4, 0.25), "center");
      });
      at(inside, () => {
        const c = K.change + 1.1;
        terminal(140, 130, 1640, 730, "redundanet@redundanet.local", [
          { s: "  RedundaNet 3 node, not yet paired. The pairing code of this Raspberry Pi:", color: C.muted, gap: 1.6 },
          { s: "    " + CODE, color: C.amber, bold: true, gap: 1.6 },
          { s: "  Change the password first: passwd", color: C.muted, gap: 1.8 },
          { s: PROMPT + "passwd", typed: (PROMPT.length + 6 * seg(t, K.change + 0.4, c - 0.2)) / (PROMPT.length + 6), cursor: t > K.copy && t < c, bold: true },
          { s: "Current password:", show: seg(t, c, c + 0.1) },
          { s: "New password:", show: seg(t, c + 0.5, c + 0.6) },
          { s: "Retype new password:", show: seg(t, c + 0.9, c + 1.0) },
          { s: "passwd: password updated successfully", color: C.ok, show: seg(t, c + 1.4, c + 1.5) },
        ], 1, 32, "#86efac");
        const cw = width("M", 32, 400, MONO);
        const r = { x: 168 + 4 * cw, y: 285, w: CODE.length * cw, h: 46 };
        ring(r, win(t, K.code, K.change - 0.1, 0.3), t, 8);
        tag(t < K.copy ? L.code : L.copied, r.x + r.w + 34, r.y + 24, win(t, K.code, K.change - 0.1, 0.3), "left", t < K.copy ? null : C.okD);
      });
    });
  }

  function diskStep(t) {
    at(win(t, K.step4 - 0.1, K.pair - 0.1, 0.4), () => {
      topBar(4, "server", 1);
      at(win(t, K.step4, K.line5 - 0.1, 0.35), () => {
        const k = e(t, K.plug, K.plug + 0.8);
        g.lineCap = "round"; g.beginPath(); g.moveTo(790, 430); g.lineTo(lerp(830, 1160, k), 430); stroke(C.amber, 12);
        piIcon(640, 430, 1.8, 1, true); diskIcon(1290, 430, 1.5, 1);
      });
      const q = K.line5, last = K.line6, asks = K.asks, cw = width("M", 30, 400, MONO);
      // First what is there, then the command that erases it.
      at(seg(t, K.line5 - 0.1, K.line5 + 0.2) * (1 - e(t, K.careful + 0.4, K.careful + 0.8)), () => {
        terminal(140, 150, 1640, 470, "redundanet@redundanet.local", [
          { s: PROMPT + "lsblk", typed: (PROMPT.length + 5 * seg(t, q, q + 0.5)) / (PROMPT.length + 5), cursor: t < q + 0.8, bold: true, gap: 1.5 },
          ...["NAME        MAJ:MIN RM   SIZE RO TYPE MOUNTPOINTS", "sda           8:0    0 931.5G  0 disk", "mmcblk0     179:0    0  29.7G  0 disk",
            "├─mmcblk0p1 179:1    0   512M  0 part /boot/firmware", "└─mmcblk0p2 179:2    0  29.2G  0 part /"].map((s, i) => ({ s, color: i === 1 ? C.fg : C.muted, bold: i === 1, show: seg(t, q + 0.9, q + 1.0) })),
        ], 1, 30, "#86efac");
        ring({ x: 168, y: 343, w: 3 * cw, h: 36 }, win(t, q + 1.2, K.careful + 0.3, 0.3), t, 6);
        ring({ x: 168 + 23 * cw, y: 343, w: 6 * cw, h: 36 }, win(t, K.size, K.careful + 0.3, 0.3), t, 6);
        tag(L.yourDisk, 960, 690, win(t, q + 1.2, K.careful + 0.3, 0.3), "center");
        tag(L.theCard, 960, 760, win(t, K.size + 0.8, K.careful + 0.3, 0.3), "center", C.line);
      });
      at(e(t, K.careful + 0.4, K.careful + 0.8), () => {
        const from = PROMPT.length, n = CMD_DISK.length, go = K.enter + 0.5;
        terminal(140, 130, 1640, 580, "redundanet@redundanet.local", [
          { s: PROMPT + CMD_DISK, typed: (from + n * seg(t, last, last + 1.5)) / (from + n), cursor: t < go, bold: true, mark: [from + n - 8, from + n], markA: win(t, K.name6, go, 0.3), gap: 1.5 },
          { s: "[sudo] password for redundanet:", color: C.muted, show: seg(t, go, go + 0.1) },
          { s: "this destroys everything on /dev/sda:", color: "#fca5a5", bold: true, show: seg(t, asks - 0.2, asks - 0.1) },
          { s: "NAME   SIZE MODEL        FSTYPE LABEL", color: C.muted, show: seg(t, asks - 0.2, asks - 0.1) },
          { s: "sda  931.5G Portable SSD", color: C.muted, show: seg(t, asks - 0.2, asks - 0.1) },
          { s: "type the device name to confirm: /dev/sda", color: C.amber, bold: true, show: seg(t, asks - 0.1, asks), typed: (33 + 8 * seg(t, asks + 1.2, asks + 2.0)) / 41, cursor: t > asks && t < asks + 2.4, gap: 1.5 },
          { s: "/dev/sda is the storage disk, labeled REDUNDANET and mounted at /mnt/storage", color: C.ok, show: seg(t, asks + 2.9, asks + 3.0) },
        ], 1, 30, "#ef4444");
        tag(L.newPassword, 168 + 33 * cw, 296, win(t, go + 0.1, K.pair - 0.3, 0.25), "left", C.priD);
        tag(L.erasesDisk, 960, 780, seg(t, K.careful + 0.6, K.careful + 0.9), "center", "#b91c1c");
        tag(L.yourName, 960, 850, win(t, K.name6, asks - 0.2, 0.25), "center");
        tag(L.again, 960, 850, win(t, asks + 0.1, K.pair - 0.3, 0.25), "center");
      });
    });
  }

  function pairStep(t) {
    at(win(t, K.pair - 0.1, K.join - 0.1, 0.4), () => {
      topBar(STEPS - 1, "laptop", 1);
      const IN = BOX.pair.form.y - 90;
      // From one machine to the other.
      at(win(t, K.pair, K.devices - 1.0, 0.4), () => {
        if (PI) piIcon(600, 450, 1.5, 1, true); else serverIcon(600, 450, 1.4, 1);
        laptopIcon(1320, 460, 1.4, 1);
        const k = e(t, K.pair + 0.6, K.devices - 1.6);
        g.save(); g.setLineDash([6, 16]); g.lineCap = "round"; g.beginPath(); g.moveTo(790, 450); g.lineTo(1130, 450); stroke(C.line, 6); g.restore();
        tag(L.code, lerp(800, 1120, k), 380, 1, "center");
        text(L.server1, 600, 640, 34, 600, C.fg); text(L.laptop1, 1320, 640, 34, 600, C.fg);
      });
      const seen = e(t, K.devices - 0.9, K.devices - 0.4);
      const toNet = e(t, K.devices + 1.2, K.devices + 1.5), top = lerp(0, IN, e(t, K.devices + 1.7, K.devices + 2.3));
      browser("waiting", AGENT, seen, 0);
      const nav = place("waiting", "network");
      ring(nav, win(t, K.devices - 0.1, K.devices + 1.2, 0.2), t, 4);
      pointer({ x: 1000, y: 800 }, mid(nav), t, K.devices - 0.3, K.devices + 0.8);
      const at1 = Math.max(K.paste, K.devices + 2.4);
      const stages = [["pair", K.devices + 1.2], ["pair-code", at1 + 0.3], ["pair-words", K.words + 0.9], ["pair-disk", K.tick + 0.9]];
      browser("pair", AGENT, toNet, top);
      stages.slice(1).forEach(([n, from]) => browser(n, AGENT, e(t, from, from + 0.25), top));
      const on = (key, a, b, pad) => ring(place("pair", key, IN), win(t, a, b, 0.2), t, pad);
      on("code", at1, K.words - 0.1, 4); on("phrase", K.words, K.tick - 0.1, 4); on("storage", K.tick, K.press - 0.1, 2);
      const sb = place("pair", "storage", IN), pb = place("pair", "button", IN), wk = place("pair", "withkey", IN);
      pointer({ x: 1000, y: 800 }, { x: sb.x + 20, y: sb.y + sb.h / 2 }, t, K.tick - 0.1, K.tick + 0.9);
      on("button", K.press, K.leave - 0.2, 6);
      // The second box is spoken of last, so the button is pressed after it.
      on("button", K.never - 1.0, K.never - 0.1, 6);
      on("withkey", K.leave, K.never - 0.3, 2);
      tag(L.leaveEmpty, wk.x + wk.w - 10, wk.y - 30, win(t, K.leave, K.never - 0.3, 0.25), "right");
      pointer({ x: 1200, y: 860 }, mid(pb), t, K.never - 1.1, K.never - 0.4);
      const ok = e(t, K.never - 0.3, K.never + 0.1);
      browser("paired" + V, AGENT, ok, 0);
      ring(place("paired" + V, "flash"), win(t, K.never + 0.2, K.join - 0.3, 0.3), t, 4);
      tag(L.stays, 944, 868, win(t, K.never + 0.3, K.join - 0.3, 0.3), "right", C.priD);
      tag(L.noKey, 976, 868, win(t, K.noKey, K.join - 0.3, 0.3), "left", C.okD);
    });
  }

  // The last page is GitHub's: drawn, with the words the form fills in.
  function issue(alpha) {
    windowFrame("github.com", alpha, 0, (y) => {
      const x = FX + 120, w = FW - 240, ink = "#1f2937", soft = "#64748b";
      text("New issue", x, y + 60, 38, 700, ink, "left");
      rr(x, y + 100, w, 66, 10); fill("#ffffff"); stroke("#cbd5e1", 2);
      text("[Join Request] Member: alex", x + 24, y + 134, 30, 500, ink, "left");
      rr(x, y + 196, w, 390, 10); fill("#ffffff"); stroke("#cbd5e1", 2);
      text("## RedundaNet 3 membership", x + 24, y + 240, 26, 700, ink, "left", MONO);
      [["Member name", "alex"], ["Member key", "abcdefghijklmnopqrstuvwxyz234567abcdefgh..."], ["Contribution GB", "500"], ["Device key", "tsrqponmlkjihgfedcba765432zyxwvutsrqponm..."], ["Device name", PI ? "redundanet" : "my-server"]]
        .forEach(([k, v], i) => { text("| " + k, x + 24, y + 306 + i * 54, 24, 400, soft, "left", MONO); text("| " + v, x + 330, y + 306 + i * 54, 24, 400, ink, "left", MONO); });
      rr(x + w - 180, y + 620, 180, 66, 10); fill("#1f883d");
      text("Create", x + w - 90, y + 654, 30, 600, "#ffffff");
    });
  }
  const CREATE = { x: FX + FW - 300, y: FY + CH + 620, w: 180, h: 66 };

  function joinStep(t) {
    at(win(t, K.join - 0.1, K.wait - 0.1, 0.4), () => {
      topBar(STEPS, ALONE ? "any" : "laptop", 1);
      const toForm = e(t, K.filled - 0.6, K.filled - 0.1), END = BOX["form" + V].submit.y - 400;
      const top = lerp(0, END, e(t, K.accept - 0.5, K.accept + 0.1));
      if (ALONE) linkScene(t); else browser("waiting", AGENT, 1, 0);
      const ov = { x: FX + 24 * SC, y: FY + CH + 93 * SC, w: 190 * SC, h: 44 * SC }, b = place("waiting", "button");
      if (!ALONE) {
        ring(ov, win(t, K.overview, K.request - 0.6, 0.2), t, 4);
        ring(b, win(t, K.request - 0.3, K.filled - 0.5, 0.2), t);
        pointer({ x: 900, y: 800 }, mid(b), t, K.request - 0.5, K.request + 0.6);
      }
      browser("form" + V, FORM, toForm, 0);
      browser("form" + V + "-name", FORM, e(t, K.name + 0.5, K.name + 0.7), top);
      browser("form" + V + "-disk", FORM, e(t, K.disk + 0.5, K.disk + 0.7), top);
      browser("form" + V + "-terms", FORM, e(t, K.accept + 0.5, K.accept + 0.6), top);
      const k = place("form" + V, "key"), n = place("form" + V, "name"), d = place("form" + V, "gb");
      ring(k, win(t, K.filled, K.name - 0.2, 0.2), t, 4);
      tag(L.filled, k.x + k.w - 20, k.y - 4, win(t, K.filled, K.name - 0.2, 0.2), "right");
      ring(n, win(t, K.name, K.disk - 0.1, 0.2), t, 4); ring(d, win(t, K.disk, K.accept - 0.5, 0.2), t, 4);
      if (L.zero) tag(L.zero, d.x + d.w - 20, d.y - 4, win(t, K.zero - 0.1, K.accept - 0.5, 0.2), "right");
      const c = place("form" + V, "terms", END), s = place("form" + V, "submit", END);
      ring(c, win(t, K.accept + 0.2, K.github - 0.1, 0.2), t, 6);
      pointer({ x: 1200, y: 840 }, mid(s), t, K.github - 0.3, K.github + 0.4);
      ring(s, win(t, K.github, K.github + 0.7, 0.2), t, 4);
      issue(e(t, K.github + 0.7, K.github + 1.0));
      ring(CREATE, win(t, K.send + 0.1, K.wait - 0.2, 0.2), t);
      pointer({ x: 1000, y: 860 }, mid(CREATE), t, K.send - 0.1, K.send + 1.0);
    });
  }

  // A day goes by.
  function aDay(t, until) {
    at(win(t, K.wait, until, 0.4), () => {
      const k = e(t, K.adds, K.day + 1.2);
      g.beginPath(); g.arc(960, 430, 150, 0, 7); fill(C.card); stroke(C.line, 6);
      g.beginPath(); g.arc(960, 430, 150, -Math.PI / 2, -Math.PI / 2 + k * Math.PI * 2); stroke(C.pri, 14);
      g.lineCap = "round";
      g.save(); g.translate(960, 430);
      g.save(); g.rotate(k * Math.PI * 2); g.beginPath(); g.moveTo(0, 0); g.lineTo(0, -70); stroke(C.fg, 10); g.restore();
      g.save(); g.rotate(k * Math.PI * 24); g.beginPath(); g.moveTo(0, 0); g.lineTo(0, -110); stroke(C.priL, 6); g.restore();
      g.beginPath(); g.arc(0, 0, 10, 0, 7); fill(C.fg);
      g.restore();
      at(seg(t, K.adds, K.adds + 0.4), () => text(L.wait, 960, 660, 40, 600, C.fg));
      at(seg(t, K.day - 0.3, K.day + 0.1), () => text(L.day, 960, 720, 40, 600, C.priL));
    });
  }

  // ---- a server alone -------------------------------------------------------

  const CMD_ALONE = "curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --no-pair --node /mnt/storage";
  const CMD_INIT = "sudo redundanet3 node init";
  const HOST = "alex@my-server";

  // Who has a Raspberry Pi and nothing else begins with the other film.
  function onlyPi(t) {
    at(win(t, K.onlyPi - 0.1, K.step1 - 0.1, 0.35), () => {
      piIcon(560, 500, 2, 1, false);
      text(L.onlyPi, 960, 400, 42, 700, C.fg, "left");
      at(seg(t, K.first, K.first + 0.3), () => text(L.piFirst, 960, 490, 36, 600, C.priL, "left"));
      at(seg(t, K.then, K.then + 0.3), () => text(L.piThen, 960, 556, 36, 600, C.priL, "left"));
      tag(L.piCard, 960, 780, seg(t, K.first + 1.2, K.first + 1.5), "center", "#b91c1c");
    });
  }

  function layStep(t) {
    at(win(t, K.step1 - 0.1, K.step2 - 0.1, 0.4), () => {
      topBar(1, "server", 1);
      at(win(t, K.step1, K.connect - 0.1, 0.4), () => serverIcon(960, 430, 1.5, 1));
      const q = K.line1, done = K.finish, n = 2 + CMD_ALONE.length;
      at(seg(t, K.connect - 0.1, K.connect + 0.3), () => {
        terminal(140, 170, 1640, 560, HOST, [
          { s: "$ " + CMD_ALONE, typed: seg(t, q, q + 1.4), cursor: t < done, bold: true, mark: [n - 12, n], markA: win(t, K.folder, done - 0.1, 0.3), gap: 2.4 },
          { s: "installed redundanet", color: C.muted, show: seg(t, done, done + 0.2), gap: 1.4 },
          { s: "laid out without an identity. Next, one of:", color: C.muted, show: seg(t, done + 0.3, done + 0.5), gap: 1.2 },
          { s: "  " + CMD_INIT, color: C.amber, bold: true, show: seg(t, done + 0.3, done + 0.5) },
        ], 1, 28, "#86efac");
        const cw = width("M", 28, 400, MONO);
        tag(L.folder, 168 + n * cw, 322, win(t, K.folder + 0.2, done - 0.1, 0.3), "right");
        const r = { x: 168 + 2 * cw, y: 456, w: CMD_INIT.length * cw, h: 42 };
        ring(r, win(t, K.next, K.step2 - 0.2, 0.3), t, 8);
        tag(L.next, r.x + r.w + 40, r.y + 21, win(t, K.next, K.step2 - 0.2, 0.3), "left");
      });
    });
  }

  function initStep(t) {
    at(win(t, K.step2 - 0.1, K.join - 0.1, 0.4), () => {
      topBar(2, "server", 1);
      const w = "alpha bravo charlie delta echo foxtrot golf hotel india juliett kilo lima".split(" ");
      const q = K.line2, seen = K.shows, b = K.back, cw = width("M", 30, 400, MONO);
      const four = [0, 3, 6, 9].map((i) => "  " + [0, 1, 2].map((j) => `${String(i + j + 1).padStart(2)}. ${w[i + j].padEnd(12)}`).join("  "));
      const ask = (k, word, from) => ({ s: `Word ${k}: ${word}`, show: seg(t, from, from + 0.1), typed: (`Word ${k}: `.length + word.length * seg(t, from + 0.2, from + 0.7)) / (`Word ${k}: `.length + word.length), bold: true });
      terminal(140, 130, 1640, 680, HOST, [
        { s: "$ " + CMD_INIT, typed: seg(t, q, q + 0.8), cursor: t < seen, bold: true, gap: 1.5 },
        { s: "Your recovery phrase. Write it down and keep it where you keep your passport;", color: C.muted, show: seg(t, seen, seen + 0.2), gap: 1.4 },
        ...four.map((s, i) => ({ s, color: C.amber, bold: true, show: seg(t, seen, seen + 0.2), gap: i === 3 ? 1.5 : 1 })),
        ask(2, "bravo", b + 0.3), ask(7, "golf", b + 1.1), { ...ask(11, "kilo", b + 1.9), gap: 1.4 },
        { s: "https://redundanet.com/join.html?key=abcdefghijklmnopqrstuvwxyz234567abcd...", color: C.priL, bold: true, show: seg(t, K.link - 0.1, K.link + 0.1) },
      ], 1, 30, "#86efac");
      ring({ x: 168, y: 334, w: 58 * cw, h: 185 }, win(t, seen + 0.3, b - 0.2, 0.3), t, 8);
      at(win(t, K.write, b - 0.3, 0.4), () => {
        paperIcon(1560, 420, 1.15, 1, seg(t, K.write + 0.3, K.only - 0.3) * 6);
        text(L.writeDown, 1560, 575, 32, 600, C.fg);
      });
      tag(L.noReset, 960, 868, win(t, K.only + 0.3, b - 0.3, 0.3), "center", "#b91c1c");
      ring({ x: 168, y: 539, w: 16 * cw, h: 135 }, win(t, b + 0.1, K.atEnd, 0.3), t, 6);
      ring({ x: 168, y: 692, w: 76 * cw, h: 45 }, win(t, K.link + 0.1, K.join - 0.2, 0.25), t, 6);
      tag(L.link, 960, 868, win(t, K.link + 0.1, K.join - 0.2, 0.25), "center");
    });
  }

  function phoneIcon(x, y, s, alpha) {
    at(alpha, () => {
      g.save(); g.translate(x, y); g.scale(s, s);
      rr(-48, -88, 96, 176, 16); fill(C.card); stroke(C.priL, 5);
      g.beginPath(); g.arc(0, 68, 6, 0, 7); fill(C.priL);
      g.restore();
    });
  }

  // The link goes from the server to a browser anywhere.
  function linkScene(t) {
    at(win(t, K.join, K.filled - 0.4, 0.35), () => {
      serverIcon(480, 450, 1.3, 1); text(L.server1, 480, 640, 34, 600, C.fg);
      laptopIcon(1230, 460, 1.3, seg(t, K.join, K.join + 0.4)); text(L.laptop1, 1230, 640, 34, 600, C.fg);
      at(seg(t, K.phone - 0.2, K.phone + 0.2), () => { phoneIcon(1580, 450, 1.2, 1); text(L.phone1, 1580, 640, 34, 600, C.fg); });
      g.save(); g.setLineDash([6, 16]); g.lineCap = "round"; g.beginPath(); g.moveTo(660, 450); g.lineTo(1050, 450); stroke(C.line, 6); g.restore();
      tag(L.link, lerp(700, 1010, e(t, K.join + 0.8, K.open + 0.8)), 380, 1, "center");
      tag(L.noSecret, 960, 780, seg(t, K.secret, K.secret + 0.3), "center", C.okD);
    });
  }

  function afterAlone(t) {
    const end = film(S.recording);
    at(win(t, K.wait - 0.1, end + 0.3, 0.4), () => {
      topBar(STEPS + 1, t > K.status - 0.3 ? "server" : null, 1);
      aDay(t, K.status - 0.3);
      const q = K.line3, add = K.last, cmd = "$ sudo redundanet3 backup add documents ", dir = "/srv/documents", cw = width("M", 32, 400, MONO);
      at(win(t, K.status - 0.3, K.daily - 0.1, 0.4), () => {
        terminal(140, 170, 1640, 480, HOST, [
          { s: "$ sudo redundanet3 status", typed: seg(t, q, q + 0.8), cursor: t < K.listed - 0.3, bold: true, gap: 1.5 },
          { s: "member: listed in the manifest", color: C.ok, bold: true, show: seg(t, K.listed - 0.3, K.listed - 0.1), gap: 2.4 },
          { s: cmd + dir, show: seg(t, add - 0.1, add), typed: seg(t, add, add + 1.1), cursor: t < add + 1.3, bold: true, mark: [cmd.length, cmd.length + dir.length], markA: seg(t, add + 1.2, add + 1.5), gap: 1.5 },
          { s: "set documents saved: /srv/documents", color: C.muted, show: seg(t, add + 1.5, add + 1.7) },
        ], 1, 32, "#86efac");
        ring({ x: 168, y: 320, w: 30 * cw, h: 44 }, win(t, K.listed, K.choose2, 0.3), t, 6);
        tag(L.youAreIn, 168 + 30 * cw + 40, 342, win(t, K.listed, K.choose2, 0.3), "left", C.okD);
        tag(L.noHome, 960, 760, win(t, K.home, K.daily - 0.2, 0.3), "center");
      });
      at(seg(t, K.daily, K.daily + 0.4), () => {
        [[L.everyDay, L.dayDoes, K.daily], [L.everyWeek, L.weekDoes, K.weekly]].forEach(([a, b, from], i) => at(lerp(0.25, 1, seg(t, from, from + 0.4)), () => {
          const x = 260 + i * 740;
          rr(x, 290, 660, 330, 22); fill(C.card); stroke(C.line, 3);
          text(a, x + 330, 375, 40, 600, C.priL); text(b, x + 330, 445, 46, 700, C.fg);
          check(x + 330, 540, 1.2, pop(seg(t, from + 0.6, from + 1.1)));
        }));
      });
    });
  }

  function after(t) {
    const end = film(S.recording);
    at(win(t, K.wait - 0.1, end + 0.3, 0.4), () => {
      topBar(STEPS + 1, t > K.notice - 0.3 ? "laptop" : null, 1);
      aDay(t, K.notice - 0.3);
      const gone = e(t, K.gone, K.gone + 0.6), toFolder = e(t, K.choose2 + 1.3, K.choose2 + 1.6), safe = e(t, K.daily - 0.3, K.daily + 0.3);
      browser("waiting", AGENT, e(t, K.notice - 0.3, K.notice + 0.2), 0);
      ring(place("waiting", "notice"), win(t, K.notice + 0.3, K.gone, 0.2), t, 4);
      browser("joined", AGENT, gone, 0);
      tag(L.youAreIn, 960, 760, win(t, K.in, K.choose2 - 0.2, 0.25), "center", C.okD);
      const b = place("joined", "button");
      ring(b, win(t, K.choose2, K.choose2 + 1.3, 0.2), t);
      pointer({ x: 1200, y: 760 }, mid(b), t, K.choose2 - 0.1, K.choose2 + 0.9);
      browser("folder", AGENT, toFolder, 0);
      ring(place("folder", "form"), win(t, K.choose2 + 1.8, K.daily - 0.3, 0.3), t, 4);
      browser("settled", AGENT, safe, 0);
      // The card at the top, down to the row of the tiles.
      const row = place("settled", "test");
      ring({ x: FX + 238 * SC, y: FY + CH + 93 * SC, w: 738 * SC, h: row.y - 18 * SC - (FY + CH + 93 * SC) }, win(t, K.daily + 0.5, K.weekly - 0.2, 0.3), t, 2);
      ring(place("settled", "test"), win(t, K.weekly, end, 0.3), t, 4);
    });
  }

  function endCard(t) {
    const s = film(S.recording) + 0.2;
    mark(960, 340, 230 * lerp(0.7, 1, pop(seg(t, s, s + 0.7))), e(t, s, s + 0.6));
    at(e(t, s + 0.2, s + 0.8), () => text(S.end.name, 960, 560, 92, 700, C.fg));
    at(e(t, s + 0.4, s + 1.0), () => text(S.end.tagline, 960, 660, 42, 500, C.muted));
    at(e(t, s + 0.6, s + 1.2), () => text(S.end.address, 960, 765, 54, 600, C.priL));
  }

  function draw(t) {
    g.globalAlpha = 1; g.setLineDash([]);
    g.fillStyle = C.bg; g.fillRect(0, 0, 1920, 1080);
    intro(t);
    if (ALONE) { onlyPi(t); layStep(t); initStep(t); joinStep(t); afterAlone(t); }
    else { step1(t); step2(t); if (PI) { cardStep(t); diskStep(t); } else step3(t); pairStep(t); joinStep(t); after(t); }
    endCard(t);
    captions(t);
  }
  // The same captions as a track of the site's player.
  const stamp = (t) => new Date(Math.round(t * 1000)).toISOString().slice(11, 23);
  window.VTT = "WEBVTT\n" + S.captions.map((c, i) => {
    const next = S.captions[i + 1];
    return `\n${stamp(film(c.at))} --> ${stamp(next ? Math.min(film(next.at) - 0.1, film(c.at) + 9) : film(S.recording))}\n${c.lines.join("\n")}\n`;
  }).join("");

  window.DURATION = DURATION;
  window.seek = (t) => draw(Math.max(0, Math.min(DURATION, t)));

  if (!/[?&]still/.test(location.search)) {
    window.ready.then(() => {
      const q = /[?&]t=([\d.]+)/.exec(location.search);
      if (q) return draw(parseFloat(q[1]));
      let start = null;
      const tick = (now) => {
        if (start === null) start = now;
        draw(((now - start) / 1000) % DURATION);
        requestAnimationFrame(tick);
      };
      requestAnimationFrame(tick);
    });
  }
})();
