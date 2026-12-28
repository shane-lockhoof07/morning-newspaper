// The boards that are tapped: each spot goes through its looks, a mouse can
// drag over several, and the board saves itself.
(function () {
  "use strict";
  var form = document.getElementById("logic"), svg = form && form.querySelector(".scene-board svg");
  if (!svg || !window.fetch || !window.URLSearchParams || !window.PointerEvent || !window.puzzleSaver) return;

  var saveSoon = window.puzzleSaver(form), field = form.elements.state;
  var state = field.value.split("").map(Number), undone = document.getElementById("undo"), history = [];
  var spots = [].map.call(svg.querySelectorAll(".spot"), function (g) {
    return {
      looks: g.children,
      hits: g.dataset.hit.split(";").map(function (h) { return h.split(" ").map(Number); }),
      lights: g.dataset.lights ? g.dataset.lights.split(" ").map(Number) : []
    };
  });
  var glows = {}, halos = {}, lit = spots.map(function () { return 0; });
  svg.querySelectorAll(".glow").forEach(function (g) { glows[g.dataset.for] = g; });
  svg.querySelectorAll(".halo").forEach(function (g) { halos[g.dataset.for] = g; });
  state.forEach(function (v, i) { if (v === 1) light(i, 1); });
  form.querySelectorAll(".needs-script").forEach(function (b) { b.classList.remove("hidden"); });

  function light(i, by) {
    spots[i].lights.forEach(function (l) {
      lit[l] += by;
      if (glows[l]) glows[l].classList.toggle("hidden", !lit[l]);
    });
  }
  function set(i, to) {
    if (state[i] === to) return;
    if (state[i] === 1) light(i, -1);
    if (to === 1) light(i, 1);
    state[i] = to;
    [].forEach.call(spots[i].looks, function (g, n) { g.classList.toggle("hidden", n + 1 !== to); });
    if (halos[i]) halos[i].classList.add("hidden");
    field.value = state.join("");
    saveSoon();
  }

  function place(e) { // in the drawing's units
    var box = svg.getBoundingClientRect(), view = svg.viewBox.baseVal;
    return [(e.clientX - box.left) / box.width * view.width, (e.clientY - box.top) / box.height * view.height];
  }
  function nearest(p) {
    var best = Infinity, at = -1;
    spots.forEach(function (s, i) {
      s.hits.forEach(function (h) {
        var dx = h[2] - h[0], dy = h[3] - h[1], l = dx * dx + dy * dy;
        var t = l ? Math.min(Math.max(((p[0] - h[0]) * dx + (p[1] - h[1]) * dy) / l, 0), 1) : 0;
        var d = Math.hypot(p[0] - h[0] - t * dx, p[1] - h[1] - t * dy);
        if (d < best) { best = d; at = i; }
      });
    });
    return { spot: at, far: best };
  }

  // A press changes the nearest spot. Dragging a mouse on gives the spots it
  // comes near the same state; a finger scrolls or zooms the page instead.
  var reach = +svg.dataset.drag, drag = null;
  function press(e, step) {
    var i = nearest(place(e)).spot, count = spots[i].looks.length + 1;
    var to = (state[i] + step + count) % count;
    history.push([[i, state[i]]]);
    undone.disabled = false;
    set(i, to);
    return to;
  }
  svg.addEventListener("pointerdown", function (e) {
    if (e.pointerType === "touch" || e.button !== 0) return;
    drag = press(e, 1);
    svg.setPointerCapture(e.pointerId);
    e.preventDefault();
  });
  svg.addEventListener("pointermove", function (e) {
    if (drag === null || !reach) return;
    var n = nearest(place(e));
    if (n.far > reach || state[n.spot] === drag) return;
    history[history.length - 1].push([n.spot, state[n.spot]]);
    set(n.spot, drag);
  });
  ["pointerup", "pointercancel"].forEach(function (t) { svg.addEventListener(t, function () { drag = null; }); });
  svg.addEventListener("click", function (e) { if (e.pointerType === "touch") press(e, 1); });
  svg.addEventListener("contextmenu", function (e) { // the other way round: a cross at once
    if (e.pointerType === "touch") return;
    e.preventDefault();
    press(e, -1);
  });
  undone.addEventListener("click", function () {
    (history.pop() || []).reverse().forEach(function (c) { set(c[0], c[1]); });
    undone.disabled = !history.length;
  });
})();
