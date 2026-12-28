// Untangle: drag the dots until no lines cross.
(function () {
  "use strict";
  var form = document.getElementById("logic"), svg = form && form.querySelector(".tangle svg");
  if (!svg || !window.fetch || !window.URLSearchParams || !window.PointerEvent || !window.puzzleSaver) return;

  var saveSoon = window.puzzleSaver(form), field = form.elements.state, undo = document.getElementById("undo");
  var dots = field.value.split(" ").map(function (p) { return p.split(",").map(Number); });
  var circles = svg.querySelectorAll("circle"), history = [];
  var lines = [].map.call(svg.querySelectorAll("line"), function (el) { return { el: el, a: +el.dataset.a, b: +el.dataset.b }; });
  form.querySelectorAll(".needs-script").forEach(function (b) { b.classList.remove("hidden"); });

  // The same test as the server's (internal/logic/untangle.go).
  function turn(a, b, c) { return Math.sign((b[0] - a[0]) * (c[1] - a[1]) - (b[1] - a[1]) * (c[0] - a[0])); }
  function on(a, b, c) {
    return turn(a, b, c) === 0 && Math.min(a[0], b[0]) <= c[0] && c[0] <= Math.max(a[0], b[0]) &&
      Math.min(a[1], b[1]) <= c[1] && c[1] <= Math.max(a[1], b[1]);
  }
  function touch(l, m) {
    var ends = [[l.a, l.b, m.a, m.b], [l.b, l.a, m.a, m.b], [l.a, l.b, m.b, m.a], [l.b, l.a, m.b, m.a]];
    for (var i = 0; i < 4; i++) {
      var x = ends[i];
      if (x[0] === x[2]) return on(dots[x[0]], dots[x[1]], dots[x[3]]) || on(dots[x[2]], dots[x[3]], dots[x[1]]);
    }
    var a = dots[l.a], b = dots[l.b], c = dots[m.a], d = dots[m.b];
    if (on(a, b, c) || on(a, b, d) || on(c, d, a) || on(c, d, b)) return true;
    return turn(a, b, c) !== turn(a, b, d) && turn(c, d, a) !== turn(c, d, b);
  }
  function show() {
    var crossed = lines.map(function () { return false; });
    lines.forEach(function (l, i) {
      for (var j = 0; j < i; j++) if ((!crossed[i] || !crossed[j]) && touch(l, lines[j])) crossed[i] = crossed[j] = true;
      l.el.setAttribute("x1", dots[l.a][0]); l.el.setAttribute("y1", dots[l.a][1]);
      l.el.setAttribute("x2", dots[l.b][0]); l.el.setAttribute("y2", dots[l.b][1]);
    });
    lines.forEach(function (l, i) { l.el.classList.toggle("crossed", crossed[i]); });
    circles.forEach(function (c, i) { c.setAttribute("cx", dots[i][0]); c.setAttribute("cy", dots[i][1]); });
    return crossed.indexOf(true) < 0;
  }
  function keep() {
    field.value = dots.map(function (d) { return d.join(","); }).join(" ");
    saveSoon(show());
  }

  function place(e) {
    var box = svg.getBoundingClientRect();
    return [(e.clientX - box.left) / box.width, (e.clientY - box.top) / box.height].map(function (v) {
      return Math.round(Math.min(Math.max(v * 1000, 20), 980));
    });
  }
  var held = null;
  svg.addEventListener("pointerdown", function (e) {
    if (e.button !== 0) return;
    var p = place(e), best = 90;
    dots.forEach(function (d, i) {
      var far = Math.hypot(d[0] - p[0], d[1] - p[1]);
      if (far < best) { best = far; held = i; }
    });
    if (held === null) return;
    history.push([held, dots[held]]);
    circles[held].classList.add("held");
    svg.setPointerCapture(e.pointerId);
    e.preventDefault();
  });
  svg.addEventListener("pointermove", function (e) {
    if (held === null) return;
    dots[held] = place(e);
    show();
  });
  ["pointerup", "pointercancel"].forEach(function (t) {
    svg.addEventListener(t, function () {
      if (held === null) return;
      circles[held].classList.remove("held");
      held = null;
      undo.disabled = false;
      keep();
    });
  });
  undo.addEventListener("click", function () {
    var last = history.pop();
    if (last) { dots[last[0]] = last[1]; keep(); }
    undo.disabled = !history.length;
  });
  show();
})();
