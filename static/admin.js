/* 后台交互：侧栏、提示、确认、复制、编辑器（Markdown / 富文本）、媒体库、菜单拖拽 */
(function () {
  "use strict";

  /* ---------- 基础兼容与错误提示 ---------- */
  if (window.NodeList && !NodeList.prototype.forEach) {
    NodeList.prototype.forEach = Array.prototype.forEach;
  }
  if (window.Element && !Element.prototype.closest) {
    Element.prototype.closest = function (selector) {
      var node = this;
      while (node) {
        if (node.matches && node.matches(selector)) return node;
        node = node.parentElement;
      }
      return null;
    };
  }

  window.addEventListener("error", function (event) {
    if (!event || !event.message) return;
    if (window.__cmsErrorShown) return;
    window.__cmsErrorShown = true;
    var bar = document.createElement("div");
    bar.className = "copy-toast is-error";
    bar.textContent = "脚本出错：" + event.message + "（刷新页面后若仍出现，请联系管理员）";
    document.body.appendChild(bar);
    setTimeout(function () { bar.remove(); }, 6000);
  });

  function csrfToken() {
    var input = document.querySelector('input[name="_csrf"]');
    return input ? input.value : "";
  }

  function toast(message, kind) {
    var box = document.createElement("div");
    box.className = "copy-toast" + (kind === "error" ? " is-error" : "");
    box.textContent = message;
    document.body.appendChild(box);
    setTimeout(function () { box.remove(); }, 2200);
  }

  /* ---------- 移动端侧栏 ---------- */
  var sidebar = document.getElementById("sidebar");
  var backdrop = document.getElementById("sidebarBackdrop");
  var menuToggle = document.getElementById("menuToggle");
  var sidebarClose = document.getElementById("sidebarClose");

  function setSidebar(open) {
    if (!sidebar) return;
    sidebar.classList.toggle("open", open);
    if (backdrop) backdrop.classList.toggle("show", open);
    if (menuToggle) menuToggle.setAttribute("aria-expanded", open ? "true" : "false");
  }

  if (menuToggle) menuToggle.addEventListener("click", function () { setSidebar(true); });
  if (sidebarClose) sidebarClose.addEventListener("click", function () { setSidebar(false); });
  if (backdrop) backdrop.addEventListener("click", function () { setSidebar(false); });
  document.addEventListener("keydown", function (event) {
    if (event.key === "Escape") setSidebar(false);
  });
  window.addEventListener("resize", function () {
    if (window.innerWidth > 1024) setSidebar(false);
  });

  /* ---------- 提示条、删除确认、复制 ---------- */
  document.addEventListener("click", function (event) {
    var close = event.target.closest(".flash-close");
    if (close && close.parentElement) close.parentElement.remove();
  });

  document.addEventListener("submit", function (event) {
    var form = event.target;
    if (!form || !form.dataset || !form.dataset.confirm) return;
    if (!window.confirm(form.dataset.confirm)) event.preventDefault();
  });

  document.addEventListener("click", function (event) {
    var btn = event.target.closest("[data-copy]");
    if (!btn) return;
    var value = btn.getAttribute("data-copy");
    if (!value) return;
    function done() { toast("已复制：" + value); }
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(value).then(done, function () { fallback(); });
    } else {
      fallback();
    }
    function fallback() {
      var input = document.createElement("textarea");
      input.value = value;
      input.style.position = "fixed";
      input.style.opacity = "0";
      document.body.appendChild(input);
      input.select();
      try { document.execCommand("copy"); done(); } catch (e) { /* ignore */ }
      input.remove();
    }
  });

  /* ---------- 设置页：存储驱动字段显隐 ---------- */
  var storageDriver = document.getElementById("storageDriver");
  if (storageDriver) {
    var storageFields = document.querySelectorAll(".storage-fields");
    var applyDriver = function () {
      storageFields.forEach(function (group) {
        var list = (group.getAttribute("data-driver") || "").split(/\s+/);
        group.hidden = list.indexOf(storageDriver.value) === -1;
      });
    };
    storageDriver.addEventListener("change", applyDriver);
    applyDriver();
  }

  /* ---------- 后台导航：分组折叠（记住状态） ---------- */
  (function () {
    var nav = document.querySelector(".admin-nav");
    if (!nav) return;
    var groups = Array.prototype.slice.call(nav.querySelectorAll(".nav-group"));
    if (!groups.length) return;
    var STORAGE_KEY = "cms-nav-collapsed";
    var load = function () {
      try {
        var raw = JSON.parse(localStorage.getItem(STORAGE_KEY) || "[]");
        return Array.isArray(raw) ? raw : [];
      } catch (e) { return []; }
    };
    var save = function (list) {
      try { localStorage.setItem(STORAGE_KEY, JSON.stringify(list)); } catch (e) { /* ignore */ }
    };
    var itemsOf = function (group) {
      var out = [];
      var el = group.nextElementSibling;
      while (el && !el.classList.contains("nav-group")) {
        if (el.classList.contains("nav-item") || el.classList.contains("nav-sub")) out.push(el);
        el = el.nextElementSibling;
      }
      return out;
    };
    var keyOf = function (group) { return (group.textContent || "").trim(); };
    var apply = function (group, isCollapsed) {
      group.classList.toggle("is-collapsed", isCollapsed);
      itemsOf(group).forEach(function (item) { item.classList.toggle("is-hidden", isCollapsed); });
    };
    groups.forEach(function (group) {
      var key = keyOf(group);
      apply(group, load().indexOf(key) !== -1);
      group.setAttribute("role", "button");
      group.setAttribute("tabindex", "0");
      var toggle = function () {
        var next = !group.classList.contains("is-collapsed");
        apply(group, next);
        var list = load().filter(function (k) { return k !== key; });
        if (next) list.push(key);
        save(list);
      };
      group.addEventListener("click", toggle);
      group.addEventListener("keydown", function (e) {
        if (e.key === "Enter" || e.key === " ") { e.preventDefault(); toggle(); }
      });
    });
    // 当前页所在的分组始终展开，避免看不到高亮项。
    var active = nav.querySelector(".nav-item.active");
    if (active) {
      var group = active.previousElementSibling;
      while (group && !group.classList.contains("nav-group")) group = group.previousElementSibling;
      if (group && group.classList.contains("is-collapsed")) {
        apply(group, false);
        save(load().filter(function (k) { return k !== keyOf(group); }));
      }
      // 菜单比一屏长时，把当前项滚到可见区域。
      if (active.scrollIntoView) active.scrollIntoView({ block: "nearest" });
    }
  })();

  /* ---------- 设置页：Logo / 站点图标上传 ---------- */
  (function () {
    var buttons = document.querySelectorAll("[data-upload-target]");
    if (!buttons.length) return;
    var upload = function (file, targetId, previewId) {
      var fd = new FormData();
      fd.append("file", file);
      return fetch("/admin/upload", {
        method: "POST",
        body: fd,
        credentials: "same-origin",
        headers: { "X-CSRF-Token": csrfToken() },
      }).then(function (res) {
        return res.json();
      }).then(function (data) {
        if (!data || !data.ok) throw new Error((data && data.error) || "上传失败");
        var input = document.getElementById(targetId);
        if (input) input.value = data.url;
        var img = previewId ? document.getElementById(previewId) : null;
        if (img) { img.src = data.url; img.hidden = false; }
        if (window.toast) toast("已上传：" + (data.name || "文件"));
        return data;
      });
    };
    buttons.forEach(function (btn) {
      btn.addEventListener("click", function () {
        var targetId = btn.getAttribute("data-upload-target");
        var previewId = btn.getAttribute("data-upload-preview");
        var picker = document.createElement("input");
        picker.type = "file";
        picker.accept = "image/*";
        picker.addEventListener("change", function () {
          if (!picker.files || !picker.files[0]) return;
          btn.disabled = true;
          upload(picker.files[0], targetId, previewId)
            .catch(function (err) { if (window.toast) toast("上传失败：" + err.message); })
            .then(function () { btn.disabled = false; });
        });
        picker.click();
      });
    });
    document.querySelectorAll("[data-upload-clear]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var input = document.getElementById(btn.getAttribute("data-upload-clear"));
        if (input) input.value = "";
        var previewId = btn.getAttribute("data-upload-preview");
        var img = previewId ? document.getElementById(previewId) : null;
        if (img) { img.hidden = true; img.removeAttribute("src"); }
      });
    });
  })();

  /* ---------- 媒体库：全选与批量删除 ---------- */
  (function () {
    var checkAll = document.getElementById("mediaCheckAll");
    var batchBtn = document.getElementById("batchDeleteBtn");
    var batchForm = document.getElementById("batchDeleteForm");
    if (!checkAll && !batchBtn) return;

    if (checkAll) {
      checkAll.addEventListener("change", function () {
        document.querySelectorAll(".media-check").forEach(function (box) {
          box.checked = checkAll.checked;
        });
      });
    }

    if (batchBtn && batchForm) {
      batchBtn.addEventListener("click", function () {
        var ids = Array.prototype.map.call(
          document.querySelectorAll(".media-check:checked"),
          function (box) { return box.value; }
        );
        if (!ids.length) { toast("先勾选要删除的文件", "error"); return; }
        if (!window.confirm("确定删除选中的 " + ids.length + " 个文件吗？文件会从存储中一并删除。")) return;
        ids.forEach(function (id) {
          var input = document.createElement("input");
          input.type = "hidden";
          input.name = "ids";
          input.value = id;
          batchForm.appendChild(input);
        });
        batchForm.submit();
      });
    }
  })();

  /* ---------- 菜单拖拽排序 ---------- */
  (function () {
    var table = document.getElementById("menuTable");
    var body = document.getElementById("menuBody");
    if (!table || !body) return;

    var dragging = null;
    var lastTarget = null;

    function allRows() {
      return Array.prototype.slice.call(body.querySelectorAll("tr.menu-row"));
    }

    function clearMarks() {
      allRows().forEach(function (row) {
        row.classList.remove("drop-target", "dragging");
      });
    }

    function childrenOf(id) {
      return allRows().filter(function (row) { return row.dataset.parent === String(id); });
    }

    function insertRow(row, target) {
      var moving = [row].concat(childrenOf(row.dataset.id));
      moving.forEach(function (item) { body.insertBefore(item, target); });
    }

    function persist() {
      var payload = allRows().map(function (row) {
        return { id: Number(row.dataset.id), parent_id: Number(row.dataset.parent || 0) };
      });
      fetch("/admin/menus/reorder", {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-CSRF-Token": csrfToken() },
        body: JSON.stringify(payload),
        credentials: "same-origin"
      }).then(function (res) {
        if (!res.ok) {
          return res.json().then(function (data) { throw new Error((data && data.error) || "保存失败"); });
        }
        toast("菜单顺序已保存");
      }).catch(function (err) {
        toast(err.message || "保存失败", "error");
      });
    }

    body.addEventListener("dragstart", function (event) {
      var row = event.target.closest("tr.menu-row");
      if (!row) return;
      dragging = row;
      row.classList.add("dragging");
      if (event.dataTransfer) {
        event.dataTransfer.effectAllowed = "move";
        event.dataTransfer.setData("text/plain", row.dataset.id);
      }
    });

    body.addEventListener("dragend", function () {
      dragging = null;
      lastTarget = null;
      clearMarks();
    });

    body.addEventListener("dragover", function (event) {
      if (!dragging) return;
      var row = event.target.closest("tr.menu-row");
      if (!row || row === dragging) return;
      if (childrenOf(dragging.dataset.id).indexOf(row) >= 0) return;
      event.preventDefault();
      if (event.dataTransfer) event.dataTransfer.dropEffect = "move";
      if (lastTarget && lastTarget !== row) lastTarget.classList.remove("drop-target");
      lastTarget = row;
      row.classList.add("drop-target");
    });

    body.addEventListener("drop", function (event) {
      if (!dragging) return;
      var target = event.target.closest("tr.menu-row");
      if (!target || target === dragging) return;
      event.preventDefault();

      var targetParent = target.dataset.parent || "0";
      var hasChildren = dragging.dataset.hasChildren === "1";

      if (hasChildren && targetParent !== "0") {
        toast("含有子菜单的项不能移到子菜单下", "error");
        clearMarks();
        return;
      }
      if (childrenOf(dragging.dataset.id).indexOf(target) >= 0) {
        clearMarks();
        return;
      }

      dragging.dataset.parent = targetParent;
      insertRow(dragging, target);
      clearMarks();
      dragging = null;
      lastTarget = null;
      persist();
    });
  })();

  /* ---------- 文章编辑器 ---------- */
  var editor = document.getElementById("editor");
  var richEditor = document.getElementById("richEditor");
  var formatSelect = document.getElementById("formatSelect");
  var postForm = document.getElementById("postForm");
  var previewPane = document.getElementById("previewPane");
  var previewToggle = document.getElementById("previewToggle");
  if (!editor) return;

  var slugInput = postForm ? postForm.querySelector('input[name="slug"]') : null;
  var titleInput = postForm ? postForm.querySelector('input[name="title"]') : null;
  var slugTouched = slugInput ? Boolean(slugInput.value) : false;

  if (slugInput) {
    slugInput.addEventListener("input", function () { slugTouched = true; });
  }
  if (titleInput && slugInput) {
    titleInput.addEventListener("blur", function () {
      if (slugTouched || !titleInput.value) return;
      var slug = titleInput.value
        .toLowerCase()
        .replace(/[^a-z0-9]+/g, "-")
        .replace(/^-+|-+$/g, "");
      if (slug) slugInput.value = slug;
    });
  }

  function isRich() {
    return Boolean(richEditor) && !richEditor.hidden;
  }
  window.__isRich = isRich;

  function syncToRich() {
    if (!richEditor) return;
    var text = editor.value.trim();
    richEditor.innerHTML = text ? renderMarkdown(text) : "";
  }

  function syncFromRich() {
    if (!isRich()) return;
    editor.value = htmlToMarkdown(richEditor.innerHTML);
  }

  function escapeHTML(value) {
    return String(value)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function escapeAttr(value) {
    return escapeHTML(value).replace(/'/g, "&#39;");
  }

  function renderMarkdown(source) {
    var lines = String(source).split(/\r?\n/);
    var html = [];
    var inCode = false;
    var inList = false;
    var pending = [];

    function flushParagraph() {
      if (!pending.length) return;
      html.push("<p>" + pending.join("<br>") + "</p>");
      pending = [];
    }
    function closeList() {
      if (inList) { html.push("</ul>"); inList = false; }
    }
    function inline(text) {
      return escapeHTML(text)
        .replace(/`([^`]+)`/g, "<code>$1</code>")
        .replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>")
        .replace(/\*([^*]+)\*/g, "<em>$1</em>")
        .replace(/~~([^~]+)~~/g, "<del>$1</del>")
        .replace(/\[([^\]]+)\]\((https?:[^)\s]+|\/[^)\s]*)\)/g, '<a href="$2" rel="noopener">$1</a>');
    }

    lines.forEach(function (line) {
      if (/^```/.test(line)) {
        if (inCode) { html.push("</code></pre>"); inCode = false; }
        else { flushParagraph(); closeList(); html.push("<pre><code>"); inCode = true; }
        return;
      }
      if (inCode) { html.push(escapeHTML(line) + "\n"); return; }

      if (!line.trim()) { flushParagraph(); closeList(); return; }

      var heading = line.match(/^(#{1,3})\s+(.*)$/);
      if (heading) {
        flushParagraph(); closeList();
        var level = heading[1].length + 1;
        html.push("<h" + level + ">" + inline(heading[2]) + "</h" + level + ">");
        return;
      }
      if (/^>\s?/.test(line)) {
        flushParagraph(); closeList();
        html.push("<blockquote>" + inline(line.replace(/^>\s?/, "")) + "</blockquote>");
        return;
      }
      if (/^[-*]\s+/.test(line)) {
        flushParagraph();
        if (!inList) { html.push("<ul>"); inList = true; }
        html.push("<li>" + inline(line.replace(/^[-*]\s+/, "")) + "</li>");
        return;
      }
      if (/^---+$/.test(line)) {
        flushParagraph(); closeList(); html.push("<hr>"); return;
      }
      flushParagraph();
      pending.push(inline(line));
    });

    if (inCode) html.push("</code></pre>");
    flushParagraph();
    closeList();
    return html.join("\n");
  }

  function htmlToMarkdown(html) {
    var box = document.createElement("div");
    box.innerHTML = html;
    var out = [];

    function walk(node, listDepth) {
      if (node.nodeType === 3) {
        var text = node.nodeValue.replace(/\s+/g, " ");
        if (text.trim()) out.push(text);
        return;
      }
      if (node.nodeType !== 1) return;
      var tag = node.tagName.toLowerCase();
      var children = function () {
        Array.prototype.forEach.call(node.childNodes, function (child) { walk(child, listDepth); });
      };
      switch (tag) {
        case "h1": case "h2": case "h3": case "h4":
          out.push("\n" + "#".repeat(Math.min(Number(tag[1]), 4)) + " ");
          children();
          out.push("\n\n");
          break;
        case "p": case "div": case "section":
          out.push("\n");
          children();
          out.push("\n\n");
          break;
        case "br": out.push("\n"); break;
        case "strong": case "b": out.push("**"); children(); out.push("**"); break;
        case "em": case "i": out.push("*"); children(); out.push("*"); break;
        case "del": case "s": out.push("~~"); children(); out.push("~~"); break;
        case "code": out.push("`"); children(); out.push("`"); break;
        case "pre": out.push("\n```\n"); children(); out.push("\n```\n\n"); break;
        case "blockquote": out.push("\n> "); children(); out.push("\n\n"); break;
        case "ul": case "ol":
          out.push("\n");
          Array.prototype.forEach.call(node.children, function (child) {
            out.push(tag === "ol" ? "1. " : "- ");
            walk(child, listDepth + 1);
            out.push("\n");
          });
          out.push("\n");
          break;
        case "li": children(); break;
        case "a":
          out.push("[");
          children();
          out.push("](" + (node.getAttribute("href") || "#") + ")");
          break;
        case "img":
          out.push("![" + (node.getAttribute("alt") || "") + "](" + (node.getAttribute("src") || "") + ")");
          break;
        case "hr": out.push("\n---\n\n"); break;
        case "table":
          // 富文本表格转 Markdown 太易丢失，保留为纯文本。
          out.push("\n");
          children();
          out.push("\n\n");
          break;
        default: children();
      }
    }

    walk(box, 0);
    return out.join("")
      .replace(/\n{3,}/g, "\n\n")
      .replace(/[ \t]+\n/g, "\n")
      .trim();
  }

  function applyFormatSwitch(next) {
    if (!formatSelect) return;
    if (next === "html") {
      syncToRich();
      editor.hidden = true;
      richEditor.hidden = false;
      if (previewPane) previewPane.hidden = true;
    } else {
      syncFromRich();
      richEditor.hidden = true;
      editor.hidden = false;
      if (previewPane) previewPane.hidden = true;
    }
    formatSelect.value = next;
  }

  if (formatSelect && richEditor) {
    applyFormatSwitch(formatSelect.value === "html" ? "html" : "markdown");
    formatSelect.addEventListener("change", function () {
      applyFormatSwitch(formatSelect.value === "html" ? "html" : "markdown");
    });
  }

  function insertIntoRich(html) {
    if (!richEditor) return;
    richEditor.focus();
    var sel = window.getSelection();
    if (!sel || !sel.rangeCount) {
      richEditor.insertAdjacentHTML("beforeend", html);
      return;
    }
    var range = sel.getRangeAt(0);
    if (!richEditor.contains(range.commonAncestorContainer)) {
      richEditor.insertAdjacentHTML("beforeend", html);
      return;
    }
    range.deleteContents();
    var fragment = range.createContextualFragment(html);
    var last = fragment.lastChild;
    range.insertNode(fragment);
    if (last) {
      range.setStartAfter(last);
      range.collapse(true);
      sel.removeAllRanges();
      sel.addRange(range);
    }
  }

  function insertText(before, after, placeholder) {
    if (!editor) return;
    var start = editor.selectionStart;
    var end = editor.selectionEnd;
    var value = editor.value;
    var selected = value.slice(start, end) || placeholder || "";
    var text = before + selected + after;
    editor.value = value.slice(0, start) + text + value.slice(end);
    var caret = start + before.length + selected.length;
    editor.setSelectionRange(caret, caret);
    editor.focus();
  }

  function wrapSelection(action) {
    if (isRich()) { richCommand(action); return; }
    switch (action) {
      case "bold": insertText("**", "**", "加粗文字"); break;
      case "italic": insertText("*", "*", "斜体文字"); break;
      case "h2": insertText("## ", "", "标题"); break;
      case "link": insertText("[", "](https://)", "链接文字"); break;
      case "quote": insertText("> ", "", "引用"); break;
      case "code": insertText("`", "`", "code"); break;
      case "ul": insertText("- ", "", "列表项"); break;
    }
  }

  function richCommand(action) {
    if (!richEditor) return;
    richEditor.focus();
    var command = "bold";
    switch (action) {
      case "bold": command = "bold"; break;
      case "italic": command = "italic"; break;
      case "code": command = "formatBlock"; break;
      case "h2": command = "formatBlock"; break;
      case "quote": command = "formatBlock"; break;
      case "ul": command = "insertUnorderedList"; break;
      case "link": {
        var url = window.prompt("链接地址", "https://");
        if (url) document.execCommand("createLink", false, url);
        return;
      }
      default: return;
    }
    if (command === "formatBlock") {
      var tag = action === "h2" ? "<h2>" : action === "quote" ? "<blockquote>" : "<pre>";
      document.execCommand(command, false, tag);
      return;
    }
    document.execCommand(command, false, null);
  }

  document.addEventListener("click", function (event) {
    var btn = event.target.closest("[data-md]");
    if (!btn) return;
    event.preventDefault();
    wrapSelection(btn.getAttribute("data-md"));
  });

  if (previewToggle && previewPane) {
    previewToggle.addEventListener("click", function () {
      if (previewPane.hidden) {
        if (isRich()) syncFromRich();
        previewPane.innerHTML = renderMarkdown(editor.value);
        previewPane.hidden = false;
        if (isRich()) richEditor.hidden = true;
        editor.hidden = true;
        previewToggle.textContent = "编辑";
      } else {
        previewPane.hidden = true;
        if (formatSelect && formatSelect.value === "html") {
          richEditor.hidden = false;
        } else {
          editor.hidden = false;
        }
        previewToggle.textContent = "预览";
      }
    });
  }

  /* ---------- 上传与媒体库 ---------- */
  function uploadOne(file) {
    var form = new FormData();
    form.append("file", file);
    return fetch("/admin/upload", {
      method: "POST",
      headers: { "X-CSRF-Token": csrfToken() },
      body: form,
      credentials: "same-origin"
    }).then(function (res) {
      return res.json();
    }).then(function (data) {
      if (!data || !data.ok) throw new Error((data && data.error) || "上传失败");
      return data;
    });
  }

  function insertMediaMarkdown(item) {
    var name = item.name || "文件";
    if (isRich()) {
      var html = item.isImage
        ? '<img src="' + escapeAttr(item.url) + '" alt="' + escapeAttr(name) + '">'
        : '<a href="' + escapeAttr(item.url) + '">' + escapeHTML(name) + "</a>";
      insertIntoRich(html + "<p></p>");
      return;
    }
    var markdown = item.isImage
      ? "![" + name + "](" + item.url + ")"
      : "[" + name + "](" + item.url + ")";
    insertText(markdown, "", "");
  }

  function uploadAndInsert(files) {
    if (!files || !files.length) return;
    var list = Array.prototype.slice.call(files);
    var chain = Promise.resolve();
    toast("正在上传 " + list.length + " 个文件…");
    list.forEach(function (file, index) {
      chain = chain.then(function () {
        return uploadOne(file).then(function (data) {
          insertMediaMarkdown(data);
          if (index === list.length - 1) toast("已插入：" + data.name);
        });
      });
    });
    chain.catch(function (err) { toast(err.message || "上传失败", "error"); });
  }

  var imageInput = document.getElementById("imageInput");
  var fileInput = document.getElementById("fileInput");
  var imageBtn = document.getElementById("uploadImageBtn");
  var fileBtn = document.getElementById("uploadFileBtn");

  document.addEventListener("click", function (event) {
    if (event.target.closest("#uploadImageBtn") && imageInput) imageInput.click();
    if (event.target.closest("#uploadFileBtn") && fileInput) fileInput.click();
    if (event.target.closest("#pickMediaBtn") && window.__openMediaPicker) window.__openMediaPicker("editor");
    if (event.target.closest("#featuredPickBtn") && window.__openMediaPicker) window.__openMediaPicker("featured");
  });

  if (imageInput) {
    imageInput.addEventListener("change", function () {
      uploadAndInsert(imageInput.files);
      imageInput.value = "";
    });
  }
  if (fileInput) {
    fileInput.addEventListener("change", function () {
      uploadAndInsert(fileInput.files);
      fileInput.value = "";
    });
  }

  function bindDropZone(el) {
    if (!el) return;
    el.addEventListener("dragover", function (event) {
      event.preventDefault();
      el.classList.add("is-dragover");
    });
    el.addEventListener("dragleave", function () {
      el.classList.remove("is-dragover");
    });
    el.addEventListener("drop", function (event) {
      if (!event.dataTransfer || !event.dataTransfer.files || !event.dataTransfer.files.length) return;
      event.preventDefault();
      el.classList.remove("is-dragover");
      uploadAndInsert(event.dataTransfer.files);
    });
    el.addEventListener("paste", function (event) {
      if (!event.clipboardData || !event.clipboardData.files || !event.clipboardData.files.length) return;
      event.preventDefault();
      uploadAndInsert(event.clipboardData.files);
    });
  }

  bindDropZone(editor);
  bindDropZone(richEditor);

  /* 特色图片：上传后回填地址 */
  var featuredImage = document.getElementById("featuredImage");
  var featuredUploadBtn = document.getElementById("featuredUploadBtn");
  if (featuredUploadBtn && featuredImage) {
    featuredUploadBtn.addEventListener("click", function () {
      var input = document.createElement("input");
      input.type = "file";
      input.accept = "image/*";
      input.addEventListener("change", function () {
        if (!input.files || !input.files.length) return;
        uploadOne(input.files[0]).then(function (data) {
          featuredImage.value = data.url;
          toast("已设置为特色图片");
        }).catch(function (err) { toast(err.message || "上传失败", "error"); });
      });
      input.click();
    });
  }

  /* ---------- 媒体库选择弹窗 ---------- */
  (function () {
    var modal = document.getElementById("mediaPicker");
    if (!modal) return;

    var grid = document.getElementById("pickerGrid");
    var empty = document.getElementById("pickerEmpty");
    var count = document.getElementById("pickerCount");
    var pageLabel = document.getElementById("pickerPage");
    var prev = document.getElementById("pickerPrev");
    var next = document.getElementById("pickerNext");
    var imagesOnly = document.getElementById("pickerImagesOnly");
    var title = document.getElementById("mediaPickerTitle");

    var state = { mode: "editor", page: 1, pages: 1 };

    function humanSize(bytes) {
      if (!bytes) return "0 B";
      var units = ["B", "KB", "MB", "GB"];
      var i = 0;
      var value = Number(bytes);
      while (value >= 1024 && i < units.length - 1) { value /= 1024; i += 1; }
      return (i === 0 ? value : value.toFixed(1)) + " " + units[i];
    }

    function open(mode) {
      state.mode = mode;
      state.page = 1;
      title.textContent = mode === "featured" ? "选择特色图片" : "从媒体库选择";
      imagesOnly.checked = mode === "featured" ? true : imagesOnly.checked;
      modal.hidden = false;
      document.body.style.overflow = "hidden";
      load(1);
    }

    function close() {
      modal.hidden = true;
      document.body.style.overflow = "";
    }

    function load(page) {
      var query = "/admin/media/json?page=" + page + (imagesOnly.checked ? "&type=image" : "");
      fetch(query, { credentials: "same-origin" })
        .then(function (res) { return res.json(); })
        .then(function (data) {
          state.page = data.page || 1;
          state.pages = data.totalPages || 1;
          render(data.items || []);
          count.textContent = "共 " + (data.total || 0) + " 个文件";
          pageLabel.textContent = "第 " + state.page + " / " + state.pages + " 页";
          prev.disabled = state.page <= 1;
          next.disabled = state.page >= state.pages;
          empty.hidden = (data.items || []).length > 0;
        })
        .catch(function () { toast("读取媒体库失败", "error"); });
    }

    function render(items) {
      grid.innerHTML = "";
      items.forEach(function (item) {
        var card = document.createElement("button");
        card.type = "button";
        card.className = "picker-item";
        var thumb = document.createElement("div");
        thumb.className = "picker-thumb";
        if (item.isImage) {
          var img = document.createElement("img");
          img.src = item.url;
          img.alt = item.name;
          img.loading = "lazy";
          thumb.appendChild(img);
        } else {
          var badge = document.createElement("span");
          badge.className = "file-badge";
          badge.textContent = "文件";
          thumb.appendChild(badge);
        }
        var name = document.createElement("p");
        name.className = "picker-name";
        name.textContent = item.name;
        var meta = document.createElement("p");
        meta.className = "picker-meta";
        meta.textContent = humanSize(item.size);
        card.appendChild(thumb);
        card.appendChild(name);
        card.appendChild(meta);
        card.addEventListener("click", function () { choose(item); });
        grid.appendChild(card);
      });
    }

    function choose(item) {
      if (state.mode === "featured") {
        if (featuredImage) featuredImage.value = item.url;
        toast("已设置为特色图片");
      } else {
        insertMediaMarkdown(item);
      }
      close();
    }

    document.addEventListener("click", function (event) {
      if (event.target.closest("[data-picker-close]")) close();
    });
    document.addEventListener("keydown", function (event) {
      if (event.key === "Escape" && !modal.hidden) close();
    });
    if (prev) prev.addEventListener("click", function () { load(state.page - 1); });
    if (next) next.addEventListener("click", function () { load(state.page + 1); });
    if (imagesOnly) imagesOnly.addEventListener("change", function () { load(1); });

    window.__openMediaPicker = open;
  })();

  /* ---------- 快捷键保存 ---------- */
  document.addEventListener("keydown", function (event) {
    if (!(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== "s") return;
    if (!postForm) return;
    event.preventDefault();
    syncFromRich();
    var submitter = postForm.querySelector('button[type="submit"]:not([name="action"])');
    if (submitter) {
      submitter.click();
    } else {
      postForm.submit();
    }
  });
})();

// 表格横向滚动：给每张表加可滚动的容器，窄屏时给一句提示。
(function () {
  document.querySelectorAll("table.table").forEach(function (table) {
    var parent = table.parentElement;
    if (!parent || parent.classList.contains("table-scroll")) return;
    var wrap = document.createElement("div");
    wrap.className = "table-scroll";
    parent.insertBefore(wrap, table);
    wrap.appendChild(table);
    var hint = document.createElement("p");
    hint.className = "table-hint";
    hint.textContent = "左右滑动查看完整表格";
    parent.insertBefore(hint, wrap);
  });
})();

// 文章列表的批量操作。
(function () {
  var form = document.getElementById("bulkForm");
  if (!form) return;
  var boxes = Array.prototype.slice.call(document.querySelectorAll(".row-check"));
  var checkAll = document.getElementById("checkAllTop");
  var checkAllBar = document.getElementById("bulkCheckAll");
  var counter = document.getElementById("bulkCount");
  var actionInput = document.getElementById("bulkAction");
  var idBox = document.getElementById("bulkIds");
  var actionBtns = Array.prototype.slice.call(document.querySelectorAll("[data-bulk]"));

  function selected() {
    return boxes.filter(function (b) { return b.checked; });
  }
  function refresh() {
    var n = selected().length;
    if (counter) counter.textContent = "已选 " + n + " 项";
    [checkAll, checkAllBar].forEach(function (el) {
      if (!el) return;
      el.checked = n > 0 && n === boxes.length;
      el.indeterminate = n > 0 && n < boxes.length;
    });
    // 没勾选时批量按钮直接置灰，省得点下去才发现没选内容。
    actionBtns.forEach(function (btn) { btn.disabled = n === 0; });
  }
  boxes.forEach(function (b) { b.addEventListener("change", refresh); });
  [checkAll, checkAllBar].forEach(function (el) {
    if (!el) return;
    el.addEventListener("change", function () {
      boxes.forEach(function (b) { b.checked = el.checked; });
      refresh();
    });
  });

  document.querySelectorAll("[data-bulk]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var list = selected();
      if (!list.length) { toast("先勾选要操作的内容"); return; }
      if (btn.dataset.confirm && !window.confirm(btn.dataset.confirm)) return;
      actionInput.value = btn.dataset.bulk;
      idBox.innerHTML = "";
      list.forEach(function (b) {
        var input = document.createElement("input");
        input.type = "hidden";
        input.name = "ids";
        input.value = b.value;
        idBox.appendChild(input);
      });
      form.submit();
    });
  });
  refresh();
})();

// 编辑器草稿自动保存：输入停止 3 秒或每 30 秒触发一次。
(function () {
  var badge = document.getElementById("autosaveBadge");
  var postForm = document.getElementById("postForm");
  if (!badge || !postForm) return;
  var postID = badge.dataset.postId;
  if (!postID) return;

  var timer = null;
  var interval = null;
  var lastSent = "";
  var busy = false;

  function field(name) {
    var el = postForm.querySelector('[name="' + name + '"]');
    if (!el) return "";
    if (el.id === "richEditor" && typeof window.__isRich === "function" && window.__isRich()) {
      return el.innerHTML;
    }
    return el.value || "";
  }
  function csrf() {
    var input = postForm.querySelector('input[name="_csrf"]');
    return input ? input.value : "";
  }
  function snapshot() {
    return JSON.stringify([field("title"), field("content"), field("excerpt"), field("format")]);
  }
  function setState(text, cls) {
    badge.textContent = text;
    badge.classList.remove("is-saving", "is-error");
    if (cls) badge.classList.add(cls);
  }
  function save(force) {
    if (busy) return;
    var snap = snapshot();
    if (!force && snap === lastSent) return;
    if (!field("title").trim()) return;
    busy = true;
    setState("保存中…", "is-saving");
    fetch("/admin/posts/autosave", {
      method: "POST",
      headers: { "X-CSRF-Token": csrf(), "Content-Type": "application/x-www-form-urlencoded" },
      credentials: "same-origin",
      body: new URLSearchParams({
        id: postID,
        title: field("title"),
        content: field("content"),
        excerpt: field("excerpt"),
        format: field("format")
      })
    }).then(function (res) { return res.json(); }).then(function (data) {
      if (!data.ok) throw new Error(data.error || "自动保存失败");
      lastSent = snap;
      setState("已自动保存 " + data.savedAt);
    }).catch(function (err) {
      setState("自动保存失败：" + err.message, "is-error");
    }).then(function () {
      busy = false;
    });
  }

  ["title", "excerpt"].forEach(function (name) {
    var el = postForm.querySelector('[name="' + name + '"]');
    if (!el) return;
    el.addEventListener("input", function () {
      clearTimeout(timer);
      timer = setTimeout(function () { save(false); }, 3000);
    });
  });
  var editor = document.getElementById("editor");
  if (editor) {
    editor.addEventListener("input", function () {
      clearTimeout(timer);
      timer = setTimeout(function () { save(false); }, 3000);
    });
  }
  var rich = document.getElementById("richEditor");
  if (rich) {
    rich.addEventListener("input", function () {
      clearTimeout(timer);
      timer = setTimeout(function () { save(false); }, 3000);
    });
  }
  interval = setInterval(function () { save(false); }, 30000);
  window.addEventListener("beforeunload", function () { clearInterval(interval); });
})();

// 侧栏方案排序：↑↓ 通过移动整行并重排隐藏的顺序值实现，提交时仍是普通表单。
(function () {
  function rowsOf(block) {
    return Array.prototype.slice.call(block.querySelectorAll(".layout-row"));
  }
  function refresh(block) {
    var rows = rowsOf(block);
    rows.forEach(function (row, index) {
      var order = row.querySelector('input[type="hidden"][name$="_n"]');
      if (order) order.value = String(index + 1);
      var up = row.querySelector('[data-move="up"]');
      var down = row.querySelector('[data-move="down"]');
      if (up) up.disabled = index === 0;
      if (down) down.disabled = index === rows.length - 1;
    });
  }
  document.querySelectorAll(".layout-block").forEach(refresh);
  document.addEventListener("click", function (event) {
    var btn = event.target.closest(".layout-block [data-move]");
    if (!btn) return;
    var row = btn.closest(".layout-row");
    var block = btn.closest(".layout-block");
    if (!row || !block) return;
    var rows = rowsOf(block);
    var index = rows.indexOf(row);
    if (btn.dataset.move === "up" && index > 0) {
      block.insertBefore(row, rows[index - 1]);
    } else if (btn.dataset.move === "down" && index < rows.length - 1) {
      block.insertBefore(rows[index + 1], row);
    } else {
      return;
    }
    refresh(block);
  });
})();

/* ---------- 设置页：按分类切换页签 ---------- */
(function () {
  "use strict";
  var tabs = document.querySelectorAll(".settings-tab");
  if (!tabs.length) return;
  var panes = document.querySelectorAll(".settings-pane");

  function show(name, scroll, updateHash) {
    var found = false;
    panes.forEach(function (pane) {
      var on = pane.getAttribute("data-pane") === name;
      pane.classList.toggle("is-active", on);
      if (on) found = true;
    });
    if (!found) return false;
    tabs.forEach(function (tab) {
      var on = tab.getAttribute("data-pane") === name;
      tab.classList.toggle("is-active", on);
      tab.setAttribute("aria-selected", on ? "true" : "false");
    });
    if (updateHash && window.history && window.history.replaceState) {
      window.history.replaceState(null, "", window.location.pathname + window.location.search + "#" + name);
    }
    if (scroll) {
      var top = tabs[0].getBoundingClientRect().top + window.pageYOffset - 12;
      window.scrollTo(0, Math.max(top, 0));
    }
    return true;
  }

  tabs.forEach(function (tab) {
    tab.addEventListener("click", function () {
      show(tab.getAttribute("data-pane"), true, true);
    });
  });

  // 支持 /admin/settings#payment 这类深链：先找元素所在页签。
  function fromHash() {
    var hash = (window.location.hash || "").replace("#", "");
    if (!hash) return false;
    if (show(hash)) return true;
    var el = document.getElementById(hash);
    if (el) {
      var pane = el.closest ? el.closest(".settings-pane") : null;
      if (pane) {
        // 把 #payment 这类锚点换成页签名，避免浏览器继续追一个隐藏元素。
        return show(pane.getAttribute("data-pane"), false, true);
      }
    }
    return false;
  }

  if (!fromHash()) show(tabs[0].getAttribute("data-pane"));
  window.addEventListener("hashchange", fromHash);

  /* ---------- 设置页：邮件模板预览与测试发送 ---------- */
  (function () {
    if (!document.querySelector("[data-mail-preview]")) return;

    function fieldValue(kind, name) {
      var el = document.querySelector('[name="mail_tpl_' + kind + '_' + name + '"]');
      return el ? el.value : "";
    }

    function payload(kind) {
      return {
        kind: kind,
        subject: fieldValue(kind, "subject"),
        text: fieldValue(kind, "text"),
        html: fieldValue(kind, "html")
      };
    }

    function postJSON(url, body) {
      return fetch(url, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json", "X-CSRF-Token": csrfToken() },
        body: JSON.stringify(body)
      }).then(function (res) {
        return res.json().catch(function () { return {}; }).then(function (data) {
          if (!res.ok || data.ok === false) throw new Error(data.error || ("请求失败（" + res.status + "）"));
          return data;
        });
      });
    }

    function closePreview() {
      var box = document.querySelector(".mail-preview-backdrop");
      if (box) box.remove();
    }

    function openPreview(data) {
      closePreview();
      var backdrop = document.createElement("div");
      backdrop.className = "mail-preview-backdrop";
      var panel = document.createElement("div");
      panel.className = "mail-preview-panel";

      var head = document.createElement("div");
      head.className = "mail-preview-head";
      var title = document.createElement("strong");
      title.textContent = "邮件预览（示例数据）";
      var close = document.createElement("button");
      close.type = "button";
      close.className = "mail-preview-close";
      close.setAttribute("aria-label", "关闭预览");
      close.textContent = "×";
      close.addEventListener("click", closePreview);
      head.appendChild(title);
      head.appendChild(close);

      var subject = document.createElement("p");
      subject.className = "mail-preview-subject";
      subject.textContent = "主题：" + data.subject;

      panel.appendChild(head);
      panel.appendChild(subject);

      if (data.html) {
        var frame = document.createElement("iframe");
        frame.className = "mail-preview-html";
        frame.setAttribute("sandbox", "");
        frame.srcdoc = data.html;
        panel.appendChild(frame);
        var note = document.createElement("p");
        note.className = "mail-preview-note";
        note.textContent = "以上为 HTML 模板渲染结果；纯文本版本：" + data.text;
        panel.appendChild(note);
      } else {
        var pre = document.createElement("pre");
        pre.className = "mail-preview-text";
        pre.textContent = data.text;
        panel.appendChild(pre);
        var hint = document.createElement("p");
        hint.className = "mail-preview-note";
        hint.textContent = "HTML 留空时按上面的纯文本发送。";
        panel.appendChild(hint);
      }

      backdrop.appendChild(panel);
      backdrop.addEventListener("click", function (event) {
        if (event.target === backdrop) closePreview();
      });
      document.addEventListener("keydown", function onKey(event) {
        if (event.key === "Escape") {
          closePreview();
          document.removeEventListener("keydown", onKey);
        }
      });
      document.body.appendChild(backdrop);
    }

    document.addEventListener("click", function (event) {
      var preview = event.target.closest("[data-mail-preview]");
      if (preview) {
        var kind = preview.getAttribute("data-mail-preview");
        preview.disabled = true;
        postJSON("/admin/settings/mail-preview", payload(kind))
          .then(openPreview)
          .catch(function (err) { toast(err.message, "error"); })
          .then(function () { preview.disabled = false; });
        return;
      }
      var send = event.target.closest("[data-mail-test]");
      if (!send) return;
      var testKind = send.getAttribute("data-mail-test");
      var row = send.closest(".mail-tpl-actions");
      var to = row ? row.querySelector(".mail-tpl-to") : null;
      var body = payload(testKind);
      body.to = to ? to.value.trim() : "";
      send.disabled = true;
      postJSON("/admin/settings/mail-test-tpl", body)
        .then(function (data) { toast(data.message || "测试邮件已发送"); })
        .catch(function (err) { toast(err.message, "error"); })
        .then(function () { send.disabled = false; });
    });
  })();
})();

/* ---------- 设置页：隐藏页签里的必填项校验失败时自动切过去 ---------- */
(function () {
  "use strict";
  var form = document.querySelector(".settings-form");
  if (!form) return;
  var tabs = document.querySelectorAll(".settings-tab");
  var panes = document.querySelectorAll(".settings-pane");
  if (!tabs.length || !panes.length) return;

  function show(name) {
    panes.forEach(function (pane) {
      pane.classList.toggle("is-active", pane.getAttribute("data-pane") === name);
    });
    tabs.forEach(function (tab) {
      tab.classList.toggle("is-active", tab.getAttribute("data-pane") === name);
    });
  }

  form.addEventListener("invalid", function (event) {
    var node = event.target;
    var pane = node && node.closest ? node.closest(".settings-pane") : null;
    if (pane) show(pane.getAttribute("data-pane"));
  }, true);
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

// 深色模式：与前台共用 cms-theme 偏好，首次进入跟随系统
(function () {
  var root = document.documentElement;
  var btn = document.getElementById("themeToggle");
  if (!btn) return;
  function label() {
    var dark = root.getAttribute("data-theme") === "dark";
    btn.setAttribute("aria-label", dark ? "切换到浅色模式" : "切换到深色模式");
    btn.setAttribute("title", dark ? "切换到浅色模式" : "切换到深色模式");
  }
  label();
  btn.addEventListener("click", function () {
    var next = root.getAttribute("data-theme") === "dark" ? "light" : "dark";
    root.setAttribute("data-theme", next);
    try { localStorage.setItem("cms-theme", next); } catch (e) { /* 隐私模式忽略 */ }
    label();
  });
})();

// 带建议值的输入框：原生 datalist 弹层跟随系统主题，浅色页面下会变黑，
// 这里改用页面内列表，颜色取自当前主题；<datalist> 只作为数据源保留。
(function () {
  var inputs = document.querySelectorAll(".combo input[list]");
  if (!inputs.length) return;
  var comboSeq = 0;

  function squash(value) {
    return String(value == null ? "" : value).replace(/\s+/g, "");
  }

  Array.prototype.forEach.call(inputs, function (input) {
    var datalist = document.getElementById(input.getAttribute("list"));
    if (!datalist) return;

    var options = [];
    Array.prototype.forEach.call(datalist.options, function (option) {
      if (option.value) options.push(option.value);
    });
    datalist.removeAttribute("id");
    input.removeAttribute("list");
    input.setAttribute("autocomplete", "off");
    input.setAttribute("role", "combobox");
    input.setAttribute("aria-autocomplete", "list");
    input.setAttribute("aria-expanded", "false");

    var root = input.parentNode;
    var menu = null;
    var active = -1;

    function items() {
      return menu ? menu.children : [];
    }

    // 已经是一个完整的快递公司名时，展开全部选项方便改选；正在输入时按输入过滤。
    function term() {
      return options.indexOf(input.value) > -1 ? "" : input.value;
    }

    function highlight(index) {
      var nodes = items();
      for (var i = 0; i < nodes.length; i++) {
        nodes[i].className = i === index ? "combo-option is-active" : "combo-option";
      }
      active = index;
      if (index > -1 && nodes[index] && nodes[index].scrollIntoView) {
        nodes[index].scrollIntoView({ block: "nearest" });
      }
    }

    function close() {
      if (!menu) return;
      menu.parentNode.removeChild(menu);
      menu = null;
      active = -1;
      root.className = "combo";
      input.setAttribute("aria-expanded", "false");
    }

    function open(term) {
      var query = squash(term);
      var matches = options.filter(function (value) {
        return query === "" || squash(value).indexOf(query) > -1;
      });
      if (!matches.length) {
        close();
        return;
      }
      if (!menu) {
        menu = document.createElement("div");
        menu.className = "combo-menu";
        menu.id = "combo-menu-" + (++comboSeq);
        menu.setAttribute("role", "listbox");
        root.appendChild(menu);
        root.className = "combo is-open";
        input.setAttribute("aria-controls", menu.id);
        input.setAttribute("aria-expanded", "true");
      }
      menu.innerHTML = "";
      active = -1;
      matches.forEach(function (value) {
        var item = document.createElement("div");
        item.className = "combo-option";
        item.setAttribute("role", "option");
        item.setAttribute("aria-selected", value === input.value ? "true" : "false");
        item.textContent = value;
        item.addEventListener("mousedown", function (event) { event.preventDefault(); });
        item.addEventListener("click", function () {
          input.value = value;
          input.dispatchEvent(new Event("input", { bubbles: true }));
          input.dispatchEvent(new Event("change", { bubbles: true }));
          close();
          input.focus();
        });
        menu.appendChild(item);
      });
      // 底部空间不够时向上展开，避免列表被视口或页面滚动截断
      var rect = input.getBoundingClientRect();
      var needed = menu.offsetHeight + 12;
      var below = window.innerHeight - rect.bottom;
      menu.className = below < needed && rect.top > below ? "combo-menu is-up" : "combo-menu";
    }

    input.addEventListener("input", function () { open(input.value); });
    input.addEventListener("focus", function () { open(term()); });
    input.addEventListener("click", function () { open(term()); });
    input.addEventListener("blur", function () {
      window.setTimeout(function () {
        if (document.activeElement !== input) close();
      }, 120);
    });
    input.addEventListener("keydown", function (event) {
      if (event.isComposing || event.keyCode === 229) return;
      var key = event.key;
      if (key === "Escape") { close(); return; }
      if (!menu) {
        if (key === "ArrowDown" || key === "ArrowUp") { open(input.value); event.preventDefault(); }
        return;
      }
      var count = items().length;
      if (key === "ArrowDown") { event.preventDefault(); highlight((active + 1) % count); }
      else if (key === "ArrowUp") { event.preventDefault(); highlight((active - 1 + count) % count); }
      else if (key === "Enter" && count) { event.preventDefault(); items()[active > -1 ? active : 0].click(); }
      else if (key === "Tab") { close(); }
    });
    document.addEventListener("mousedown", function (event) {
      if (menu && !root.contains(event.target)) close();
    });
    if (input.form) input.form.addEventListener("submit", close);
  });
})();

// 编辑器吸底动作栏：滚过标题区之后才出现，避免一进页面就挡住内容。
(function () {
  var bar = document.getElementById("editorActionbar");
  if (!bar || !document.getElementById("postForm")) return;
  var open = false;
  var threshold = 260;
  function sync() {
    var show = window.scrollY > threshold;
    if (show === open) return;
    open = show;
    bar.hidden = !show;
    document.body.classList.toggle("actionbar-open", show);
  }
  window.addEventListener("scroll", sync, { passive: true });
  window.addEventListener("resize", sync);
  sync();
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

  window.addEventListener("resize", function () { if (menu) place(); });
  window.addEventListener("scroll", close);
  document.addEventListener("reset", close, true);

  Array.prototype.forEach.call(document.querySelectorAll("select"), function (sel) {
    if (!sel.multiple && sel.size <= 1) enhance(sel);
  });
})();
