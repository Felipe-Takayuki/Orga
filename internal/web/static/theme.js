(function () {
  var key = "orga-theme";
  var root = document.documentElement;
  var mq = window.matchMedia ? window.matchMedia("(prefers-color-scheme: light)") : null;

  function saved() {
    try {
      var v = localStorage.getItem(key);
      return v === "light" || v === "dark" ? v : "";
    } catch (_) {
      return "";
    }
  }

  function effective() {
    var s = saved();
    if (s) return s;
    return mq && mq.matches ? "light" : "dark";
  }

  function apply(theme) {
    if (theme === "light" || theme === "dark") {
      root.dataset.theme = theme;
    } else {
      delete root.dataset.theme;
    }
  }

  function syncButtons() {
    var curr = effective();
    var next = curr === "dark" ? "claro" : "escuro";
    var label = "Mudar para tema " + next;
    document.querySelectorAll("[data-theme-toggle]").forEach(function (btn) {
      btn.setAttribute("aria-label", label);
      btn.setAttribute("title", label);
      btn.dataset.currentTheme = curr;
    });
  }

  apply(saved());

  document.addEventListener("DOMContentLoaded", function () {
    syncButtons();
    document.addEventListener("click", function (ev) {
      var btn = ev.target && ev.target.closest ? ev.target.closest("[data-theme-toggle]") : null;
      if (!btn) return;
      var next = effective() === "dark" ? "light" : "dark";
      apply(next);
      try {
        localStorage.setItem(key, next);
      } catch (_) {}
      syncButtons();
    });
  });

  if (mq && mq.addEventListener) {
    mq.addEventListener("change", function () {
      if (!saved()) syncButtons();
    });
  }
})();
