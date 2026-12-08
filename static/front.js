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
