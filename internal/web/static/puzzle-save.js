// Saves a puzzle while you fill it in, for every puzzle page. puzzleSaver
// returns the function to call when something changed: soon, or at once if now.
window.puzzleSaver = function (form) {
  "use strict";
  var timer = null, unsaved = false, saving = false;
  function body() {
    var b = new URLSearchParams(new FormData(form));
    b.set("do", "autosave");
    return b;
  }
  function save() {
    clearTimeout(timer);
    timer = null;
    if (saving) { timer = setTimeout(save, 300); return; } // one at a time, in order
    unsaved = false;
    saving = true;
    fetch(form.action, { method: "POST", body: body(), credentials: "same-origin" }).then(function (r) {
      if (!r.ok || r.redirected) throw new Error("not saved");
      return r.json();
    }).then(function (r) {
      saving = false;
      document.getElementById("save").classList.add("hidden");
      if (r.solved) document.getElementById("solved").classList.remove("hidden");
    }).catch(function () { // offline or signed out: offer the button, and try again later
      saving = false;
      unsaved = true;
      document.getElementById("save").classList.remove("hidden");
    });
  }
  function leaving() {
    if (unsaved && navigator.sendBeacon) { navigator.sendBeacon(form.action, body()); unsaved = false; }
  }
  var posting = false;
  form.addEventListener("submit", function () { posting = true; clearTimeout(timer); });
  window.addEventListener("pagehide", function () { if (!posting) leaving(); });
  document.addEventListener("visibilitychange", function () { if (document.hidden && !posting) leaving(); });
  return function (now) {
    unsaved = true;
    clearTimeout(timer);
    timer = setTimeout(save, now ? 0 : 1200);
  };
};
