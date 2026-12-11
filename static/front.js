/* 前台交互：主题切换、移动端导航、提示关闭、锚点平滑滚动 */
(function () {
  "use strict";

  var root = document.documentElement;
  var themeBtn = document.getElementById("themeToggle");
  var themeLabel = themeBtn ? themeBtn.querySelector(".theme-label") : null;

  function paintLabel() {
    if (themeLabel) {
      var day = (themeBtn && themeBtn.dataset.labelDay) || "日间模式";
      var night = (themeBtn && themeBtn.dataset.labelNight) || "夜间模式";
      themeLabel.textContent = root.getAttribute("data-theme") === "dark" ? day : night;
    }
  }

  function setTheme(value) {
    root.setAttribute("data-theme", value);
    try { localStorage.setItem("cms-theme", value); } catch (e) { /* 隐私模式下忽略 */ }
    paintLabel();
  }

  paintLabel();

  if (themeBtn) {
    themeBtn.addEventListener("click", function () {
      setTheme(root.getAttribute("data-theme") === "dark" ? "light" : "dark");
    });
  }

  // 移动端左侧导航
  var rail = document.getElementById("rail");
  var veil = document.getElementById("veil");
  var openBtn = document.getElementById("railToggle");

  function setRail(open) {
    if (!rail) return;
    rail.classList.toggle("is-open", open);
    document.body.classList.toggle("rail-open", open);
  }

  if (openBtn) openBtn.addEventListener("click", function () { setRail(true); });
  if (veil) veil.addEventListener("click", function () { setRail(false); });
  if (rail) {
    rail.addEventListener("click", function (event) {
      if (event.target.closest("a")) setRail(false);
    });
  }
  document.addEventListener("keydown", function (event) {
    if (event.key === "Escape") setRail(false);
  });
  window.addEventListener("resize", function () {
    if (window.innerWidth > 1024) setRail(false);
  });

  // 关闭提示条
  document.addEventListener("click", function (event) {
    var close = event.target.closest(".flash-close");
    if (close && close.parentElement) close.parentElement.remove();
  });

  // 二级菜单展开 / 收起
  document.addEventListener("click", function (event) {
    var caret = event.target.closest("[data-rail-caret]");
    if (!caret) return;
    event.preventDefault();
    event.stopPropagation();
    var item = caret.closest(".rail-item");
    var sub = item ? item.querySelector(".rail-sub") : null;
    if (sub) sub.classList.toggle("is-open");
  });
  document.addEventListener("keydown", function (event) {
    if (event.key !== "Enter" && event.key !== " ") return;
    var caret = event.target.closest && event.target.closest("[data-rail-caret]");
    if (!caret) return;
    event.preventDefault();
    var item = caret.closest(".rail-item");
    var sub = item ? item.querySelector(".rail-sub") : null;
    if (sub) sub.classList.toggle("is-open");
  });

  // 锚点平滑滚动
  document.addEventListener("click", function (event) {
    var link = event.target.closest('a[href^="#"]');
    if (!link) return;
    var id = link.getAttribute("href");
    if (id.length < 2) return;
    var target = document.querySelector(id);
    if (!target) return;
    event.preventDefault();
    target.scrollIntoView({ behavior: "smooth", block: "start" });
  });
})();

/* 首页幻灯片：自动轮播 + 左右按钮 + 圆点 */
(function () {
  var root = document.getElementById("heroSlides");
  if (!root) return;
  var slides = Array.prototype.slice.call(root.querySelectorAll(".slide"));
  if (slides.length < 2) return;
  var dots = Array.prototype.slice.call(root.querySelectorAll(".slide-dots button"));
  var idx = 0;
  var timer = null;
  var go = function (n) {
    idx = (n + slides.length) % slides.length;
    slides.forEach(function (el, i) { el.classList.toggle("is-active", i === idx); });
    dots.forEach(function (el, i) { el.classList.toggle("is-on", i === idx); });
  };
  var play = function () {
    play.stop();
    timer = setInterval(function () { go(idx + 1); }, 6000);
  };
  play.stop = function () { if (timer) { clearInterval(timer); timer = null; } };
  root.addEventListener("click", function (e) {
    var nav = e.target.closest("[data-slide]");
    var dot = e.target.closest("[data-goto]");
    if (nav) { go(idx + (nav.getAttribute("data-slide") === "next" ? 1 : -1)); play(); }
    if (dot) { go(parseInt(dot.getAttribute("data-goto"), 10)); play(); }
  });
  root.addEventListener("mouseenter", function () { play.stop(); });
  root.addEventListener("mouseleave", play);
  if (!window.matchMedia("(prefers-reduced-motion: reduce)").matches) play();
})();

/* 回到顶部 */
(function () {
  var top = document.getElementById("floatTop");
  if (top) {
    top.addEventListener("click", function () {
      window.scrollTo({ top: 0, behavior: "smooth" });
    });
  }
})();

/* 列表自动加载：滚动到「加载更多」附近时自动取下一页，按钮和分页链接都保留 */
(function () {
  var list = document.getElementById("feedList");
  var btn = document.getElementById("feedMore");
  var hint = document.getElementById("feedMoreHint");
  if (!list || !btn) return;

  var loading = false;
  var ended = false;
  var text = {
    loading: (hint && hint.getAttribute("data-loading")) || "正在加载…",
    done: (hint && hint.getAttribute("data-done")) || "已经到底了。",
    failed: (hint && hint.getAttribute("data-failed")) || "加载失败，点按钮重试，或用底部分页。"
  };

  function setHint(value) {
    if (hint) hint.textContent = value;
  }

  function finish() {
    ended = true;
    btn.hidden = true;
    setHint(text.done);
  }

  function load() {
    var next = btn.getAttribute("data-next");
    if (loading || ended || !next) return;
    loading = true;
    btn.disabled = true;
    setHint(text.loading);

    fetch(next, { credentials: "same-origin", headers: { "X-Requested-With": "fetch" } })
      .then(function (res) {
        if (!res.ok) throw new Error("HTTP " + res.status);
        return res.text();
      })
      .then(function (html) {
        var doc = new DOMParser().parseFromString(html, "text/html");
        var cards = doc.querySelectorAll(".feed-list .card");
        if (!cards.length) { finish(); return; }
        for (var i = 0; i < cards.length; i++) {
          list.appendChild(document.importNode(cards[i], true));
        }
        var nextBtn = doc.getElementById("feedMore");
        var nextURL = nextBtn ? nextBtn.getAttribute("data-next") : "";
        if (nextURL) {
          btn.setAttribute("data-next", nextURL);
          btn.disabled = false;
          setHint("");
        } else {
          finish();
        }
      })
      .catch(function () {
        // 失败时不自动重试，让用户点按钮或走底部分页链接。
        btn.disabled = false;
        setHint(text.failed);
      })
      .then(function () { loading = false; });
  }

  btn.addEventListener("click", load);

  if ("IntersectionObserver" in window && btn.getAttribute("data-next")) {
    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (entry.isIntersecting) load();
      });
    }, { rootMargin: "600px 0px" });
    io.observe(btn);
  }
})();

// 图片加载失败时的体面降级：头像回退首字，封面回退渐变色块，避免破图与 alt 文字叠在内容上
(function () {
  function fallback(img) {
    if (!img || img.tagName !== "IMG" || img.dataset.fallback) return;
    var holder = img.parentElement;
    if (!holder) return;
    var cls = String(holder.className || "");
    var isAvatar = /avatar/.test(cls) || /avatar/.test(img.className || "");
    var isThumb = /thumb|cover|slide/.test(cls) || /thumb|cover/.test(img.className || "");
    if (!isAvatar && !isThumb) return;
    img.dataset.fallback = "1";
    var name = String(img.alt || "").trim();
    if (!isAvatar) holder.classList.add("is-img-fallback");
    img.remove();
    if (isAvatar) {
      var span = document.createElement("span");
      span.className = "img-fallback";
      span.textContent = name ? Array.from(name)[0].toUpperCase() : "·";
      holder.appendChild(span);
    }
  }
  document.addEventListener("error", function (event) { fallback(event.target); }, true);
  function sweep() {
    Array.prototype.forEach.call(document.images, function (img) {
      if (img.complete && img.naturalWidth === 0) fallback(img);
    });
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", sweep);
  else sweep();
})();
