(function () {
  try {
    var t = localStorage.getItem("urmail.theme");
    var isDark =
      t === "dark" ||
      ((!t || t === "system") &&
        window.matchMedia("(prefers-color-scheme: dark)").matches);
    if (isDark) {
      document.documentElement.classList.add("dark");
      document.documentElement.style.colorScheme = "dark";
    }
  } catch (e) {}
})();
