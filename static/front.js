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
    if (openBtn) openBtn.setAttribute("aria-expanded", open ? "true" : "false");
  }

  if (openBtn) openBtn.addEventListener("click", function () { setRail(true); });
  if (veil) veil.addEventListener("click", function () { setRail(false); });
  if (rail) {
    rail.addEventListener("click", function (event) {
      // 箭头只负责展开子菜单，不让它触发“点链接关闭抽屉”，否则手机上一点就收起
      if (event.target.closest("[data-rail-caret]")) return;
      if (event.target.closest("a")) setRail(false);
    });
  }
  document.addEventListener("keydown", function (event) {
    if (event.key === "Escape") setRail(false);
  });
  var railResizeTimer = null;
  window.addEventListener("resize", function () {
    if (railResizeTimer) window.clearTimeout(railResizeTimer);
    railResizeTimer = window.setTimeout(function () {
      if (window.innerWidth > 1024) setRail(false);
    }, 150);
  });

  // 关闭提示条
  document.addEventListener("click", function (event) {
    var close = event.target.closest(".flash-close");
    if (close && close.parentElement) close.parentElement.remove();
  });

  // 二级菜单展开 / 收起
  function toggleRailSub(caret) {
    var item = caret.closest(".rail-item");
    var sub = item ? item.querySelector(".rail-sub") : null;
    if (!sub) return;
    var opened = sub.classList.toggle("is-open");
    caret.setAttribute("aria-expanded", opened ? "true" : "false");
  }
  document.addEventListener("click", function (event) {
    var caret = event.target.closest("[data-rail-caret]");
    if (!caret) return;
    event.preventDefault();
    event.stopPropagation();
    toggleRailSub(caret);
  });
  document.addEventListener("keydown", function (event) {
    if (event.key !== "Enter" && event.key !== " ") return;
    var caret = event.target.closest && event.target.closest("[data-rail-caret]");
    if (!caret) return;
    event.preventDefault();
    toggleRailSub(caret);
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
  var pager = document.querySelector(".home-pager");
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
        if (pager) pager.hidden = false;
        setHint(text.failed);
      })
      .then(function () { loading = false; });
  }

  btn.addEventListener("click", load);

  if ("IntersectionObserver" in window && btn.getAttribute("data-next")) {
    // 自动加载可用时收起底部分页，避免和「加载更多」三套翻页并存；失败时再放出来。
    if (pager) pager.hidden = true;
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

// 文章页阅读辅助：正文目录、阅读进度条、代码块复制按钮
(function () {
  "use strict";

  var body = document.querySelector(".reader-body");
  if (!body) return;

  var article = document.querySelector(".reader");
  var copyLabel = (article && article.getAttribute("data-copy-label")) || "复制";
  var copiedLabel = (article && article.getAttribute("data-copied-label")) || "已复制";

  function slug(text) {
    return String(text || "")
      .trim()
      .toLowerCase()
      .replace(/[^\w\u4e00-\u9fff\s-]/g, "")
      .replace(/\s+/g, "-")
      .slice(0, 48);
  }

  // ---- 目录：三个以上标题才值得占版面 ----
  var toc = document.getElementById("postToc");
  var tocList = toc ? toc.querySelector(".toc-list") : null;
  var headings = Array.prototype.slice.call(body.querySelectorAll("h2, h3"));
  var tocLinks = [];

  if (toc && tocList && headings.length >= 3) {
    var seen = {};
    headings.forEach(function (h, i) {
      var id = slug(h.textContent) || "section-" + (i + 1);
      if (seen[id]) id = id + "-" + (i + 1);
      seen[id] = true;
      h.id = id;
      var li = document.createElement("li");
      if (h.tagName === "H3") li.className = "is-sub";
      var a = document.createElement("a");
      a.href = "#" + id;
      a.textContent = String(h.textContent || "").trim();
      li.appendChild(a);
      tocList.appendChild(li);
      tocLinks.push({ heading: h, link: a });
    });
    toc.hidden = false;
    var wide = window.matchMedia("(min-width: 820px)");
    toc.open = wide.matches;
    toc.addEventListener("click", function (event) {
      var hit = event.target;
      var a = hit && hit.closest ? hit.closest("a") : null;
      if (a && !wide.matches) toc.open = false;
    });
  }

  // ---- 阅读进度 ----
  var progress = document.getElementById("readProgress");
  var progressBar = progress ? progress.querySelector("i") : null;

  function paint() {
    if (progressBar) {
      var rect = body.getBoundingClientRect();
      var total = rect.height - window.innerHeight;
      var done = -rect.top;
      var pct = total > 0 ? Math.min(1, Math.max(0, done / total)) : (done > 0 ? 1 : 0);
      progressBar.style.width = (pct * 100).toFixed(2) + "%";
    }
    if (!tocLinks.length) return;
    var current = null;
    var limit = Math.min(240, window.innerHeight * 0.4);
    for (var i = 0; i < tocLinks.length; i++) {
      if (tocLinks[i].heading.getBoundingClientRect().top <= limit) current = tocLinks[i];
      else break;
    }
    // 滚到页底时直接把最后一节标为当前，避免最后一节永远高亮不到。
    if (window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 4) {
      current = tocLinks[tocLinks.length - 1];
    }
    tocLinks.forEach(function (item) {
      item.link.classList.toggle("is-current", item === current);
    });
  }

  var ticking = false;
  function onScroll() {
    if (ticking) return;
    ticking = true;
    window.requestAnimationFrame(function () {
      ticking = false;
      paint();
    });
  }

  window.addEventListener("scroll", onScroll, { passive: true });
  window.addEventListener("resize", onScroll);
  paint();

  // ---- 代码块复制：包一层定位容器，右上角放按钮 ----
  function legacyCopy(text) {
    return new Promise(function (resolve, reject) {
      var area = document.createElement("textarea");
      area.value = text;
      area.setAttribute("readonly", "");
      area.style.position = "fixed";
      area.style.top = "-1000px";
      document.body.appendChild(area);
      area.select();
      try {
        document.execCommand("copy") ? resolve() : reject(new Error("copy failed"));
      } catch (err) {
        reject(err);
      } finally {
        document.body.removeChild(area);
      }
    });
  }

  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      // 非 HTTPS 或权限被拒时退回 execCommand，别让按钮点了没反应。
      return navigator.clipboard.writeText(text).catch(function () { return legacyCopy(text); });
    }
    return legacyCopy(text);
  }

  Array.prototype.forEach.call(body.querySelectorAll("pre"), function (pre) {
    var host = pre.parentElement;
    if (host && host.classList.contains("code-wrap")) return;
    var wrap = document.createElement("div");
    wrap.className = "code-wrap";
    pre.parentNode.insertBefore(wrap, pre);
    wrap.appendChild(pre);

    var btn = document.createElement("button");
    btn.type = "button";
    btn.className = "code-copy";
    btn.textContent = copyLabel;
    wrap.appendChild(btn);

    var timer = null;
    btn.addEventListener("click", function () {
      var code = pre.querySelector("code") || pre;
      copyText(code.innerText || "").then(function () {
        btn.textContent = copiedLabel;
        btn.classList.add("is-done");
      }).catch(function () {
        btn.textContent = copyLabel;
      }).then(function () {
        window.clearTimeout(timer);
        timer = window.setTimeout(function () {
          btn.textContent = copyLabel;
          btn.classList.remove("is-done");
        }, 1600);
      });
    });
  });
})();

// 正文图片放大：点图出大图，Esc 或点背景关闭，← → 切换
(function () {
  "use strict";

  var body = document.querySelector(".reader-body");
  if (!body) return;
  var article = document.querySelector(".reader");
  function label(name, fallback) {
    var v = article && article.getAttribute(name);
    return v || fallback;
  }
  var closeLabel = label("data-lb-close", "关闭");
  var prevLabel = label("data-lb-prev", "上一张");
  var nextLabel = label("data-lb-next", "下一张");
  var zoomLabel = label("data-lb-zoom", "查看大图");

  var shots = Array.prototype.slice.call(body.querySelectorAll("img")).filter(function (img) {
    return img.getAttribute("src") && !img.closest("a");
  });
  if (!shots.length) return;

  var box = null, pic = null, cap = null, at = 0, lastFocus = null;

  function build() {
    box = document.createElement("div");
    box.className = "lightbox";
    box.hidden = true;
    box.setAttribute("role", "dialog");
    box.setAttribute("aria-modal", "true");
    box.innerHTML =
      '<button class="lb-btn lb-close" type="button"></button>' +
      '<button class="lb-btn lb-prev" type="button"></button>' +
      '<button class="lb-btn lb-next" type="button"></button>' +
      '<figure class="lb-figure"><img alt=""><figcaption class="lb-cap"></figcaption></figure>';
    pic = box.querySelector("img");
    cap = box.querySelector(".lb-cap");
    box.querySelector(".lb-close").textContent = "×";
    box.querySelector(".lb-prev").textContent = "‹";
    box.querySelector(".lb-next").textContent = "›";
    box.querySelector(".lb-close").setAttribute("aria-label", closeLabel);
    box.querySelector(".lb-prev").setAttribute("aria-label", prevLabel);
    box.querySelector(".lb-next").setAttribute("aria-label", nextLabel);

    box.addEventListener("click", function (e) {
      if (e.target === box) close();
    });
    box.querySelector(".lb-close").addEventListener("click", close);
    box.querySelector(".lb-prev").addEventListener("click", function () { show(at - 1); });
    box.querySelector(".lb-next").addEventListener("click", function () { show(at + 1); });
    document.body.appendChild(box);
  }

  function show(i) {
    at = (i + shots.length) % shots.length;
    var src = shots[at];
    pic.src = src.currentSrc || src.src;
    pic.alt = src.getAttribute("alt") || "";
    var text = src.getAttribute("alt") || "";
    cap.textContent = text;
    cap.hidden = !text;
    var many = shots.length > 1;
    box.querySelector(".lb-prev").hidden = !many;
    box.querySelector(".lb-next").hidden = !many;
  }

  function open(i) {
    if (!box) build();
    lastFocus = document.activeElement;
    show(i);
    box.hidden = false;
    document.body.classList.add("lb-open");
    box.querySelector(".lb-close").focus();
  }

  function close() {
    if (!box || box.hidden) return;
    box.hidden = true;
    document.body.classList.remove("lb-open");
    if (lastFocus && lastFocus.focus) lastFocus.focus();
  }

  shots.forEach(function (img, i) {
    img.classList.add("is-zoomable");
    img.tabIndex = 0;
    img.setAttribute("role", "button");
    img.setAttribute("aria-label", zoomLabel + (img.getAttribute("alt") ? "：" + img.getAttribute("alt") : ""));
    img.addEventListener("click", function () { open(i); });
    img.addEventListener("keydown", function (e) {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        open(i);
      }
    });
  });

  document.addEventListener("keydown", function (e) {
    if (!box || box.hidden) return;
    if (e.key === "Escape") { e.preventDefault(); close(); }
    else if (e.key === "ArrowLeft") { e.preventDefault(); show(at - 1); }
    else if (e.key === "ArrowRight") { e.preventDefault(); show(at + 1); }
  });
})();

// 侧栏一个模块都没渲染出来时（后台把模块全关了），让正文占满整行。
(function () {
  var aside = document.querySelector(".aside");
  if (!aside || aside.querySelector(".widget")) return;
  document.body.classList.add("no-aside");
})();

// 自定义文件选择：选中后显示文件名，而不是浏览器原生的“未选择文件”。
(function () {
  document.addEventListener("change", function (event) {
    var input = event.target;
    if (!input || input.type !== "file" || !input.classList || !input.classList.contains("file-pick-input")) return;
    var pick = input.closest ? input.closest(".file-pick") : null;
    var name = pick ? pick.querySelector("[data-file-name]") : null;
    if (!name) return;
    var files = input.files;
    if (!files || !files.length) {
      name.textContent = name.getAttribute("data-empty") || "未选择文件";
    } else if (files.length === 1) {
      name.textContent = files[0].name;
    } else {
      name.textContent = files.length + " 个文件";
    }
  });
})();

// 自定义下拉：保留原生 select 负责表单值和键盘，只替换展开的选项面板。
(function () {
  var menu = null;
  var owner = null;
  var active = -1;

  function close() {
    if (menu && menu.parentNode) menu.parentNode.removeChild(menu);
    if (owner) owner.setAttribute("aria-expanded", "false");
    menu = null;
    owner = null;
    active = -1;
  }

  function place() {
    if (!menu || !owner) return;
    var r = owner.getBoundingClientRect();
    var mw = menu.offsetWidth;
    var mh = menu.offsetHeight;
    var left = r.left;
    if (left + mw > window.innerWidth - 8) left = window.innerWidth - mw - 8;
    if (left < 8) left = 8;
    var top = r.bottom + 4;
    if (top + mh > window.innerHeight - 8) {
      var above = r.top - mh - 4;
      if (above >= 8) top = above;
    }
    menu.style.left = left + "px";
    menu.style.top = top + "px";
  }

  function paint() {
    if (!menu) return;
    Array.prototype.forEach.call(menu.children, function (el, i) {
      el.classList.toggle("is-active", i === active);
    });
  }

  function choose(sel, index) {
    var opt = sel.options[index];
    if (!opt) return;
    close();
    if (sel.value !== opt.value) {
      sel.value = opt.value;
      sel.dispatchEvent(new Event("change", { bubbles: true }));
    }
    sel.focus();
  }

  function open(sel, start) {
    close();
    if (!sel || sel.disabled || sel.multiple || sel.size > 1 || !sel.options.length) return;
    owner = sel;
    menu = document.createElement("div");
    menu.className = "pick-menu";
    menu.setAttribute("role", "listbox");
    Array.prototype.forEach.call(sel.options, function (opt, i) {
      var b = document.createElement("button");
      b.type = "button";
      b.className = "pick-option";
      b.setAttribute("role", "option");
      b.setAttribute("aria-selected", opt.selected ? "true" : "false");
      b.textContent = opt.text;
      b.addEventListener("mousedown", function (e) { e.preventDefault(); });
      b.addEventListener("click", function (e) { e.preventDefault(); choose(sel, i); });
      menu.appendChild(b);
    });
    document.body.appendChild(menu);
    menu.style.minWidth = Math.round(sel.getBoundingClientRect().width) + "px";
    sel.setAttribute("aria-expanded", "true");
    active = typeof start === "number" ? start : sel.selectedIndex;
    if (active < 0) active = 0;
    if (active >= menu.children.length) active = menu.children.length - 1;
    paint();
    place();
    scrollActive();
  }

  function scrollActive() {
    if (!menu || !menu.children[active]) return;
    var el = menu.children[active];
    var top = el.offsetTop;
    var bottom = top + el.offsetHeight;
    if (top < menu.scrollTop) menu.scrollTop = top;
    else if (bottom > menu.scrollTop + menu.clientHeight) menu.scrollTop = bottom - menu.clientHeight;
  }

  function move(delta) {
    if (!menu) return;
    var n = menu.children.length;
    if (!n) return;
    active = (active + delta + n) % n;
    paint();
    scrollActive();
  }

  function enhance(sel) {
    if (sel.getAttribute("data-pick-ready")) return;
    sel.setAttribute("data-pick-ready", "1");
    sel.setAttribute("aria-haspopup", "listbox");
    sel.setAttribute("aria-expanded", "false");

    sel.addEventListener("mousedown", function (e) {
      if (e.button !== 0) return;
      e.preventDefault();
      sel.focus();
      if (owner === sel) close();
      else open(sel);
    });
    sel.addEventListener("click", function (e) { e.preventDefault(); });

    sel.addEventListener("keydown", function (e) {
      var key = e.key;
      if (owner !== sel) {
        if (key === "Enter" || key === " " || key === "ArrowDown" || key === "ArrowUp") {
          e.preventDefault();
          open(sel, sel.selectedIndex + (key === "ArrowUp" ? -1 : 0));
        }
        return;
      }
      if (key === "Escape") { e.preventDefault(); close(); }
      else if (key === "ArrowDown") { e.preventDefault(); move(1); }
      else if (key === "ArrowUp") { e.preventDefault(); move(-1); }
      else if (key === "Enter" || key === " ") { e.preventDefault(); choose(sel, active); }
      else if (key === "Tab") { close(); }
    });

    sel.addEventListener("blur", function () {
      if (owner !== sel) return;
      setTimeout(function () { if (owner === sel) close(); }, 0);
    });

    sel.addEventListener("change", function () {
      if (owner === sel) open(sel);
    });
  }

  document.addEventListener("mousedown", function (e) {
    if (!menu) return;
    if (menu.contains(e.target) || owner === e.target) return;
    close();
  });

  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape" && menu) close();
  });

  var placeTimer = null;
  window.addEventListener("resize", function () {
    if (placeTimer) window.clearTimeout(placeTimer);
    placeTimer = window.setTimeout(function () { if (menu) place(); }, 150);
  });
  window.addEventListener("scroll", close, { passive: true });
  document.addEventListener("reset", close, true);

  Array.prototype.forEach.call(document.querySelectorAll("select"), function (sel) {
    if (!sel.multiple && sel.size <= 1) enhance(sel);
  });
})();
