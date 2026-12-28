// Typing in a sudoku or towers: arrow keys move, the row, column and region
// light up, small notes can go in a square, and the grid saves itself. The
// page also works without it.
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
  var notes = form.elements.notes.value.split(","), noting = document.getElementById("notes");
  while (notes.length < size * size) notes.push("");
  noting.addEventListener("click", function () {
    noting.setAttribute("aria-pressed", noting.getAttribute("aria-pressed") !== "true");
    if (cell !== null) go(cell);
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
  function changed(c) {
    was[c] = inputs[c].value;
    inputs[c].parentNode.classList.remove("wrong");
    showNotes(c);
    saveSoon(Object.keys(inputs).every(function (k) { return inputs[k].value; }));
  }

  function digit(i) { return inputs[i] ? inputs[i].value : squares[i].querySelector("b").textContent; }
  function show() {
    var at = +cell, here = digit(at), region = squares[at].dataset.region;
    squares.forEach(function (td, i) {
      var sees = Math.floor(i / size) === Math.floor(at / size) || i % size === at % size ||
        region !== "-1" && td.dataset.region === region;
      td.classList.toggle("sees", sees && i !== at);
      td.classList.toggle("here", i === at);
      td.classList.toggle("same", i !== at && here !== "" && digit(i) === here);
    });
    form.elements.at.value = cell;
  }
  function go(c) {
    cell = String(c);
    if (document.activeElement !== inputs[cell]) inputs[cell].focus();
    inputs[cell].select();
    show();
  }
  function arrow(right, down) { // to the next square that isn't given
    var row = Math.floor(cell / size) + down, col = cell % size + right;
    for (; row >= 0 && row < size && col >= 0 && col < size; row += down, col += right) {
      if (inputs[row * size + col]) { go(row * size + col); return; }
    }
  }
  function allowed(d) { return /[1-9]/.test(d) && +d <= size; }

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
        case "ArrowLeft": arrow(-1, 0); break;
        case "ArrowRight": arrow(1, 0); break;
        case "ArrowUp": arrow(0, -1); break;
        case "ArrowDown": arrow(0, 1); break;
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

  // Back to where a button was pressed; leave a phone's keyboard closed.
  if (inputs[form.dataset.at]) {
    cell = form.dataset.at;
    if (window.matchMedia && window.matchMedia("(hover: hover)").matches) go(cell); else show();
  }
})();
