// Crossword typing for the puzzle page: the cursor follows the word, the
// arrow keys move, and the grid saves itself. The page also works without it.
(function () {
  "use strict";
  var form = document.getElementById("puzzle");
  if (!form || !window.fetch || !window.URLSearchParams || !window.puzzleSaver) return;

  var inputs = {}; // by square
  form.querySelectorAll(".xw input").forEach(function (el) { inputs[el.name.slice(1)] = el; });
  var words = [].map.call(form.querySelectorAll(".clues li"), function (li) {
    return { li: li, id: li.dataset.id, down: li.dataset.id.slice(-1) === "D", cells: li.dataset.cells.split(" ") };
  });
  var size = form.querySelectorAll(".xw tr").length;
  var bar = document.getElementById("current-clue");
  var fields = form.elements; // word, at and clue say where the cursor is
  var down = false, cell = null, word = null;
  var saveSoon = window.puzzleSaver(form);
  function changed(c) {
    inputs[c].parentNode.classList.remove("wrong");
    saveSoon(Object.keys(inputs).every(function (k) { return inputs[k].value; }));
  }

  form.querySelectorAll(".needs-script").forEach(function (b) { b.classList.remove("hidden"); });
  document.getElementById("save").classList.add("hidden");
  bar.classList.remove("hidden");

  function wordAt(c, isDown) {
    return words.find(function (w) { return w.down === isDown && w.cells.indexOf(c) >= 0; });
  }
  function show() {
    word = wordAt(cell, down);
    words.forEach(function (w) { w.li.classList.toggle("on", w === word); });
    Object.keys(inputs).forEach(function (c) {
      inputs[c].parentNode.classList.toggle("in-word", word.cells.indexOf(c) >= 0);
      inputs[c].parentNode.classList.toggle("here", c === cell);
    });
    fields.word.value = word.cells.join(" ");
    fields.at.value = cell;
    fields.clue.value = word.id;
    bar.textContent = word.id + "  " + word.li.querySelector("span").textContent;
    var list = word.li.parentNode; // scroll the list, never the page
    list.scrollTop = word.li.offsetTop - list.offsetTop - list.clientHeight / 3;
  }
  function go(c) {
    if (!inputs[c]) return;
    cell = c;
    if (document.activeElement !== inputs[c]) inputs[c].focus();
    inputs[c].select();
    show();
  }
  function goWord(w) {
    down = w.down;
    go(w.cells.find(function (c) { return !inputs[c].value; }) || w.cells[0]);
  }
  function nextWord(step) { goWord(words[(words.indexOf(word) + step + words.length) % words.length]); }
  function move(step) { // along the current word
    var c = word.cells[word.cells.indexOf(cell) + step];
    if (c !== undefined) go(c);
  }
  function arrow(isDown, step) {
    if (down !== isDown) { down = isDown; show(); return; } // first press turns
    var n = +cell;
    for (;;) {
      var col = n % size;
      if (!isDown && (col + step < 0 || col + step >= size)) return;
      n += isDown ? step * size : step;
      if (n < 0 || n >= size * size) return;
      if (inputs[n]) { go(String(n)); return; }
    }
  }

  // ---- keys and taps ----
  Object.keys(inputs).forEach(function (c) {
    var el = inputs[c], wasHere = false;
    el.addEventListener("mousedown", function () { wasHere = cell === c && document.activeElement === el; });
    el.addEventListener("click", function () {
      if (wasHere && wordAt(c, !down)) down = !down; // a second tap turns
      go(c);
    });
    el.addEventListener("focus", function () { if (cell !== c) go(c); });
    el.addEventListener("input", function () { // also phone keyboards, which send no keys
      var l = el.value.toUpperCase().replace(/[^A-Z]/g, "").slice(-1);
      el.value = l;
      changed(c);
      if (l) move(1);
    });
    el.addEventListener("keydown", function (e) {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      switch (e.key) {
        case "ArrowLeft": arrow(false, -1); break;
        case "ArrowRight": arrow(false, 1); break;
        case "ArrowUp": arrow(true, -1); break;
        case "ArrowDown": arrow(true, 1); break;
        case " ": down = !down; show(); break;
        case "Enter": nextWord(1); break;
        case "Tab": nextWord(e.shiftKey ? -1 : 1); break;
        case "Backspace":
          if (!el.value) move(-1);
          if (inputs[cell].value) { inputs[cell].value = ""; changed(cell); }
          break;
        default: return;
      }
      e.preventDefault();
    });
  });
  words.forEach(function (w) { w.li.addEventListener("click", function () { goWord(w); }); });
  bar.addEventListener("click", function () { down = !down; go(cell); });

  // Start at the first clue, or where a button was pressed, but leave a
  // phone's keyboard closed until a tap.
  var hover = window.matchMedia && window.matchMedia("(hover: hover)").matches;
  var back = words.find(function (w) { return w.id === form.dataset.word; });
  if (back) {
    down = back.down;
    cell = form.dataset.at;
    if (hover) go(cell); else show();
  } else {
    cell = words[0].cells[0];
    if (hover) goWord(words[0]); else show();
  }
})();
