// The print page's Print button. Without the script, use the browser's own
// Print (Ctrl+P), which prints the same sheet.
(function () {
  "use strict";
  var b = document.getElementById("print");
  if (!b || !window.print) return;
  b.classList.remove("hidden");
  b.addEventListener("click", function () { window.print(); });
})();
