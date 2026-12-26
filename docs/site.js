/*
 * What every page of the RedundaNet website does with a script: the menu's
 * button on a narrow screen, the mark on the menu's link to the page that is
 * open, and the buttons that copy a command. A page works without it: the
 * links wrap under the name and a command is selected by hand.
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
})();
