(function () {
  var armed = true;
  function show(reason) {
    if (!armed) return;
    armed = false;
    var root = document.getElementById("root");
    if (root && root.childElementCount > 0) return;
    var isDark = document.documentElement.classList.contains("dark");
    var isZh = /^zh\b/i.test(navigator.language || "");
    var el = document.createElement("div");
    el.setAttribute("data-testid", "boot-failure-overlay");
    el.setAttribute("role", "alert");
    el.style.cssText =
      "position:fixed;inset:0;z-index:2147483647;display:flex;flex-direction:column;" +
      "align-items:center;justify-content:center;gap:12px;background:" +
      (isDark ? "#09090b" : "#f9f9fb") +
      ";color:" +
      (isDark ? "#f4f4f5" : "#1f2937") +
      ";font:14px/1.6 system-ui,-apple-system,sans-serif;padding:24px;text-align:center";
    var title = isZh ? "页面资源加载失败" : "Failed to load page assets";
    var body = isZh
      ? "应用静态资源未能加载，可能是网络中断或版本刚更新。请重试加载。"
      : "Static application assets could not be loaded, possibly due to a network interruption or a recent update. Please reload.";
    var btnText = isZh ? "重新加载" : "Reload";

    var titleEl = document.createElement("div");
    titleEl.style.cssText = "font-size:16px;font-weight:600";
    titleEl.textContent = title;

    var bodyEl = document.createElement("div");
    bodyEl.style.maxWidth = "420px";
    bodyEl.textContent = body;

    var btn = document.createElement("button");
    btn.type = "button";
    btn.setAttribute("data-testid", "boot-failure-reload");
    btn.style.cssText =
      "margin-top:4px;padding:8px 20px;border:0;border-radius:8px;background:#2563eb;color:#fff;font-size:14px;font-weight:600;cursor:pointer";
    btn.textContent = btnText;
    btn.addEventListener("click", function () {
      window.location.reload();
    });

    el.appendChild(titleEl);
    el.appendChild(bodyEl);
    el.appendChild(btn);
    document.body.appendChild(el);
    if (reason) console.error("[urmail] boot failure:", reason);
  }
  window.__urmailBootFailure = function () {
    show("explicit");
  };
  window.addEventListener(
    "error",
    function (event) {
      var target = event.target;
      if (
        target &&
        (target.tagName === "SCRIPT" || target.tagName === "LINK")
      ) {
        show(target.src || target.href || "subresource");
      }
    },
    true,
  );
  window.__urmailBooted = false;
  setTimeout(function () {
    var root = document.getElementById("root");
    if (!window.__urmailBooted && (!root || root.childElementCount === 0)) {
      show("watchdog");
    }
  }, 8000);
})();
