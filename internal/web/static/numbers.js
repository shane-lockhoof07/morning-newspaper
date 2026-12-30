// Typing in a sudoku or towers: arrow keys move, the row, column and region
// light up, small notes can go in a square, and the grid saves itself. N turns
// notes on and off. The page also works without it.
(function () {
  "use strict";
  var form = document.getElementById("logic");
  if (!form || !window.fetch || !window.URLSearchParams || !window.puzzleSaver) return;

  var table = form.querySelector(".sk:not(.sample)"), size = +table.dataset.size;
  var squares = table.querySelectorAll("td"), inputs = {}, was = {}, cell = null;
  table.querySelectorAll("input").forEach(function (el) { var c = el.name.slice(1); inputs[c] = el; was[c] = el.value; });
  var saveSoon = window.puzzleSaver(form);
  form.querySelectorAll(".needs-script").forEach(function (b) { b.classList.remove("hidden"); });
  document.getElementById("save").classList.add("hidden");

  // Notes are kept as a list with a place for every square: "12,,349,...".
  var notes = form.elements.notes.value.split(","), noting = document.getElementById("notes-button");
  while (notes.length < size * size) notes.push("");
  function toggleNotes() { noting.setAttribute("aria-pressed", noting.getAttribute("aria-pressed") !== "true"); }
  noting.addEventListener("click", function () {
    toggleNotes();
    if (cell !== null) go(cell);
  });
  document.addEventListener("keydown", function (e) {
    if (e.key.toLowerCase() !== "n" || e.repeat || e.ctrlKey || e.metaKey || e.altKey) return;
    toggleNotes();
    e.preventDefault();
  });
  function note(c, d) {
    var at = notes[c].indexOf(d);
    notes[c] = at >= 0 ? notes[c].replace(d, "") : (notes[c] + d).split("").sort().join("");
    showNotes(c);
  }
  function showNotes(c) {
    inputs[c].parentNode.querySelector(".notes").textContent = inputs[c].value ? "" : notes[c].split("").join(" ");
    form.elements.notes.value = notes.join(",");
  }
  // A number that is placed can't go in the squares it sees any more.
  function clearNotes(c, d) {
    Object.keys(inputs).forEach(function (o) {
      if (o === c || notes[o].indexOf(d) < 0 || !sees(+c, +o)) return;
      notes[o] = notes[o].replace(d, "");
      showNotes(o);
    });
  }
  function changed(c) {
    if (inputs[c].value && inputs[c].value !== was[c]) clearNotes(c, inputs[c].value);
    was[c] = inputs[c].value;
    inputs[c].parentNode.classList.remove("wrong");
    showNotes(c);
    count();
    saveSoon(Object.keys(inputs).every(function (k) { return inputs[k].value; }));
  }

  function digit(i) { return inputs[i] ? inputs[i].value : squares[i].querySelector("b").textContent; }
  function sees(a, b) { // the same row, column or region
    var region = squares[a].dataset.region;
    return Math.floor(a / size) === Math.floor(b / size) || a % size === b % size ||
      region !== "-1" && squares[b].dataset.region === region;
  }
  function count() { // grey out the numbers that are all there
    var n = {};
    squares.forEach(function (td, i) { n[digit(i)] = (n[digit(i)] || 0) + 1; });
    document.querySelectorAll("#placed span").forEach(function (s) {
      s.classList.toggle("done", (n[s.dataset.digit] || 0) >= size);
    });
  }
  function show() {
    var at = +cell, here = digit(at);
    squares.forEach(function (td, i) {
      td.classList.toggle("sees", i !== at && sees(at, i));
      td.classList.toggle("here", i === at);
      td.classList.toggle("same", i !== at && here !== "" && digit(i) === here);
    });
    form.elements.at.value = inputs[cell] ? cell : "";
  }
  function go(c) {
    cell = String(c);
    var el = inputs[cell] || squares[cell]; // a given can be picked too, but not changed
    if (document.activeElement !== el) el.focus();
    if (inputs[cell]) el.select();
    show();
  }
  function arrow(right, down) { // to the next square to fill in
    var row = Math.floor(cell / size) + down, col = cell % size + right;
    for (; row >= 0 && row < size && col >= 0 && col < size; row += down, col += right) {
      if (inputs[row * size + col]) { go(row * size + col); return; }
    }
  }
  function allowed(d) { return /[1-9]/.test(d) && +d <= size; }

  var arrows = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };
  table.addEventListener("keydown", function (e) {
    if (!arrows[e.key] || cell === null || e.ctrlKey || e.metaKey || e.altKey) return;
    arrow(arrows[e.key][0], arrows[e.key][1]);
    e.preventDefault();
  });
  squares.forEach(function (td, i) {
    if (inputs[i]) return;
    td.tabIndex = -1;
    td.addEventListener("click", function () { go(i); });
  });

  Object.keys(inputs).forEach(function (c) {
    var el = inputs[c];
    el.addEventListener("focus", function () { if (cell !== c) go(c); });
    el.addEventListener("click", function () { go(c); });
    el.addEventListener("input", function () { // also phone keyboards, which send no keys
      var d = el.value.split("").filter(allowed).pop() || "";
      if (d && noting.getAttribute("aria-pressed") === "true") {
        el.value = was[c];
        if (!was[c]) note(c, d);
      } else if (d || el.value === "") {
        el.value = d;
      } else {
        el.value = was[c]; // a stray letter does nothing
      }
      changed(c);
      show();
      el.select();
    });
    el.addEventListener("keydown", function (e) {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      switch (e.key) {
        case "Backspace": case "Delete": case " ": case "0":
          if (el.value) el.value = ""; else notes[c] = "";
          changed(c);
          show();
          break;
        default: return;
      }
      e.preventDefault();
    });
  });

  count();

  // Back to where a button was pressed; leave a phone's keyboard closed.
  if (inputs[form.dataset.at]) {
    cell = form.dataset.at;
    if (window.matchMedia && window.matchMedia("(hover: hover)").matches) go(cell); else show();
  }
})();
