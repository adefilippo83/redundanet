/*
 * What every page of the RedundaNet website does with a script: the menu's
 * button on a narrow screen, the mark on the menu's link to the page that is
 * open, the buttons that copy a command, and the film at the top of the home
 * page. A page works without it: the links wrap under the name, a command is
 * selected by hand, and the film is a player with its controls.
 */
(function () {
  "use strict";

  var nav = document.querySelector(".site-nav");
  var toggle = nav && nav.querySelector(".nav-toggle");
  if (toggle) {
    toggle.addEventListener("click", function () {
      var open = nav.classList.toggle("open");
      toggle.setAttribute("aria-expanded", open ? "true" : "false");
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && nav.classList.contains("open")) {
        nav.classList.remove("open");
        toggle.setAttribute("aria-expanded", "false");
        toggle.focus();
      }
    });
  }

  // The menu's link to this page says so.
  var here = location.pathname.replace(/index\.html$/, "");
  document.querySelectorAll(".nav-links a[href^='/']").forEach(function (a) {
    var to = a.getAttribute("href");
    if (to === here || (to !== "/" && to.slice(-1) === "/" && here.indexOf(to) === 0)) {
      a.setAttribute("aria-current", "page");
    }
  });

  function select(el) {
    var range = document.createRange();
    range.selectNodeContents(el);
    var sel = window.getSelection();
    sel.removeAllRanges();
    sel.addRange(range);
  }

  // A button with the class "copy" copies the command beside it, or the text
  // its data-copy names. Where the browser refuses, the command is selected.
  document.addEventListener("click", function (e) {
    var button = e.target.closest && e.target.closest(".copy, [data-copy]");
    if (!button) return;
    var code = button.parentNode.querySelector("code");
    var text = button.getAttribute("data-copy") || (code ? code.textContent : "");
    if (!text) return;
    function done() {
      button.classList.add("done");
      setTimeout(function () { button.classList.remove("done"); }, 1600);
    }
    if (!navigator.clipboard || !navigator.clipboard.writeText) {
      if (code) select(code);
      return;
    }
    navigator.clipboard.writeText(text).then(done, function () { if (code) select(code); });
  });

  // The film at the top of the home page is covered by a few of its scenes,
  // which move without a sound while they are on the screen. They stand still
  // for a reader whose system asks for less motion or for less data, and the
  // small button stops and starts them. The large one opens the film.
  var frame = document.querySelector(".film-frame");
  if (frame) {
    var full = frame.querySelector(".film-full");
    var scenes = frame.querySelector(".film-cover video");
    var hold = frame.querySelector(".film-hold");
    var less = window.matchMedia("(prefers-reduced-motion: reduce)").matches ||
      !!(navigator.connection && navigator.connection.saveData);
    var held = less;
    var seen = false;
    var move = function () {
      var on = seen && !held && !frame.classList.contains("open");
      if (on && scenes.paused) {
        var p = scenes.play();
        if (p) p.catch(function (e) { if (e.name === "NotAllowedError") { held = true; move(); } });
      } else if (!on && !scenes.paused) {
        scenes.pause();
      }
      hold.setAttribute("aria-pressed", held ? "true" : "false");
    };
    hold.addEventListener("click", function () { held = !held; seen = true; move(); });
    frame.querySelector(".film-play").addEventListener("click", function () {
      frame.classList.add("open");
      move();
      full.focus();
      full.play();
    });
    if (window.IntersectionObserver) {
      new IntersectionObserver(function (e) { seen = e[e.length - 1].isIntersecting; move(); }, { threshold: 0.25 }).observe(frame);
    } else {
      held = true;
      move();
    }
  }

  // One film speaks at a time.
  document.addEventListener("play", function (e) {
    if (e.target.muted) return;
    document.querySelectorAll("video").forEach(function (v) {
      if (v !== e.target && !v.muted && !v.paused) v.pause();
    });
  }, true);
})();
