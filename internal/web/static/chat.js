(function () {
  var form = document.getElementById("chat-form");
  var feed = document.getElementById("chat-feed");
  var input = document.getElementById("chat-input");
  var sendBtn = document.getElementById("chat-send");
  var presence = document.getElementById("chat-presence");
  var presenceLabel = document.getElementById("chat-presence-label");
  var clearForm = document.getElementById("chat-clear-form");
  var markTpl = document.getElementById("orga-mark-tpl");

  if (!form || !feed || !input || !sendBtn) return;

  var busy = false;
  var reducedMotion = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  function scrollBottom(force) {
    var nearBottom = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 120;
    if (force || nearBottom) {
      feed.scrollTop = feed.scrollHeight;
    }
  }

  function autoSize() {
    input.style.height = "auto";
    var max = 132;
    input.style.height = Math.min(input.scrollHeight, max) + "px";
  }

  function setPresence(active, text) {
    if (presence) presence.classList.toggle("is-busy", active);
    if (presenceLabel) presenceLabel.textContent = text;
  }

  function nowClock() {
    var d = new Date();
    var h = String(d.getHours()).padStart(2, "0");
    var m = String(d.getMinutes()).padStart(2, "0");
    return h + ":" + m;
  }

  function cloneMark() {
    if (markTpl && markTpl.content) {
      return markTpl.content.cloneNode(true);
    }
    var span = document.createElement("span");
    span.textContent = "O";
    return span;
  }

  function removeEmptyState() {
    var empty = document.getElementById("chat-empty");
    if (empty) empty.remove();
  }

  function appendUserBubble(text) {
    removeEmptyState();
    var art = document.createElement("article");
    art.className = "msg msg-user";

    var bubble = document.createElement("div");
    bubble.className = "msg-bubble";
    var p = document.createElement("p");
    p.className = "msg-text";
    p.textContent = text;
    bubble.appendChild(p);

    var tm = document.createElement("time");
    tm.className = "msg-time";
    tm.textContent = nowClock();

    art.appendChild(bubble);
    art.appendChild(tm);
    feed.appendChild(art);
    scrollBottom(true);
  }

  function createOrgaBubble() {
    var art = document.createElement("article");
    art.className = "msg msg-orga is-live";

    var avatar = document.createElement("div");
    avatar.className = "msg-avatar orga-live is-thinking";
    avatar.setAttribute("aria-hidden", "true");
    avatar.appendChild(cloneMark());

    var col = document.createElement("div");
    col.className = "msg-col";

    var bubble = document.createElement("div");
    bubble.className = "msg-bubble";

    var stage = document.createElement("div");
    stage.className = "msg-stage";
    stage.textContent = "Recebendo sua mensagem…";
    bubble.appendChild(stage);

    var p = document.createElement("p");
    p.className = "msg-text";
    p.hidden = true;
    bubble.appendChild(p);

    var tasksWrap = document.createElement("div");
    tasksWrap.className = "chat-tasks-wrap";
    tasksWrap.hidden = true;
    bubble.appendChild(tasksWrap);

    var tm = document.createElement("time");
    tm.className = "msg-time";
    tm.hidden = true;

    col.appendChild(bubble);
    col.appendChild(tm);
    art.appendChild(avatar);
    art.appendChild(col);
    feed.appendChild(art);
    scrollBottom(true);

    return {
      root: art,
      avatar: avatar,
      bubble: bubble,
      stage: stage,
      text: p,
      tasksWrap: tasksWrap,
      time: tm
    };
  }

  function finishTasks(slot, tasksHTML) {
    if (!tasksHTML) return;
    var ul = document.createElement("ul");
    ul.className = "tasks chat-tasks";
    ul.innerHTML = tasksHTML;
    slot.tasksWrap.innerHTML = "";
    slot.tasksWrap.appendChild(ul);
    slot.tasksWrap.hidden = false;
    if (window.htmx && typeof window.htmx.process === "function") {
      window.htmx.process(ul);
    }
    scrollBottom(false);
  }

  function revealReply(slot, payload) {
    var full = payload.reply || "";
    slot.avatar.classList.remove("is-thinking");
    slot.avatar.classList.add("is-settled");
    slot.stage.hidden = true;
    slot.text.hidden = false;

    if (payload.time) {
      slot.time.textContent = payload.time;
      slot.time.hidden = false;
    }

    if (reducedMotion || !full) {
      slot.text.textContent = full;
      slot.root.classList.remove("is-live");
      finishTasks(slot, payload.tasks_html);
      scrollBottom(true);
      return Promise.resolve();
    }

    var chunks = full.match(/\S+\s*|\s+/g) || [full];
    var step = chunks.length > 90 ? 3 : chunks.length > 40 ? 2 : 1;
    var delay = chunks.length > 90 ? 18 : 24;

    var textNode = document.createTextNode("");
    var caret = document.createElement("span");
    caret.className = "typing-caret";
    caret.setAttribute("aria-hidden", "true");
    slot.text.textContent = "";
    slot.text.appendChild(textNode);
    slot.text.appendChild(caret);

    return new Promise(function (resolve) {
      var idx = 0;
      var timer = null;
      var skipped = false;

      function complete() {
        if (timer) clearInterval(timer);
        slot.bubble.removeEventListener("click", onSkip);
        slot.text.textContent = full;
        slot.root.classList.remove("is-live");
        finishTasks(slot, payload.tasks_html);
        scrollBottom(false);
        resolve();
      }

      function onSkip() {
        if (skipped) return;
        skipped = true;
        complete();
      }

      slot.bubble.addEventListener("click", onSkip);

      timer = setInterval(function () {
        if (skipped) return;
        var next = Math.min(idx + step, chunks.length);
        textNode.nodeValue += chunks.slice(idx, next).join("");
        idx = next;
        scrollBottom(false);
        if (idx >= chunks.length) {
          complete();
        }
      }, delay);
    });
  }

  function showError(slot, msg) {
    slot.avatar.classList.remove("is-thinking");
    slot.root.classList.remove("is-live");
    slot.stage.hidden = true;
    slot.text.hidden = false;
    slot.text.classList.add("is-error");
    slot.text.textContent = msg;
    slot.time.textContent = nowClock();
    slot.time.hidden = false;
    scrollBottom(true);
  }

  function parseSSEBlock(block) {
    var lines = block.split(/\r?\n/);
    var eventName = "message";
    var dataLines = [];
    for (var i = 0; i < lines.length; i++) {
      var line = lines[i];
      if (!line || line[0] === ":") continue;
      if (line.indexOf("event:") === 0) {
        eventName = line.slice(6).trim();
      } else if (line.indexOf("data:") === 0) {
        dataLines.push(line.slice(5).trim());
      }
    }
    if (!dataLines.length) return null;
    try {
      return { event: eventName, data: JSON.parse(dataLines.join("\n")) };
    } catch (_) {
      return null;
    }
  }

  async function sendMessage(rawText) {
    var text = rawText.trim();
    if (!text || busy) return;

    busy = true;
    sendBtn.disabled = true;
    form.classList.add("is-sending");
    input.value = "";
    autoSize();
    setPresence(true, "Pensando…");

    appendUserBubble(text);
    var slot = createOrgaBubble();

    var csrfInput = form.querySelector('input[name="csrf"]');
    var body = new URLSearchParams();
    body.set("csrf", csrfInput ? csrfInput.value : "");
    body.set("mensagem", text);

    try {
      var resp = await fetch(form.getAttribute("action") || "/conversa/stream", {
        method: "POST",
        headers: {
          "Accept": "text/event-stream",
          "Content-Type": "application/x-www-form-urlencoded;charset=UTF-8"
        },
        body: body.toString(),
        credentials: "same-origin"
      });

      if (resp.status === 401 || resp.status === 403 || resp.redirected) {
        window.location.reload();
        return;
      }
      if (!resp.ok || !resp.body) {
        throw new Error("HTTP " + resp.status);
      }

      var reader = resp.body.getReader();
      var decoder = new TextDecoder();
      var buffer = "";
      var donePayload = null;
      var streamError = null;

      while (true) {
        var chunk = await reader.read();
        if (chunk.done) break;
        buffer += decoder.decode(chunk.value, { stream: true });

        var parts = buffer.split(/\r?\n\r?\n/);
        buffer = parts.pop() || "";

        for (var i = 0; i < parts.length; i++) {
          var ev = parseSSEBlock(parts[i]);
          if (!ev) continue;
          if (ev.event === "status" && ev.data && ev.data.label) {
            slot.stage.textContent = ev.data.label;
            setPresence(true, ev.data.label);
          } else if (ev.event === "done") {
            donePayload = ev.data;
          } else if (ev.event === "error") {
            streamError = (ev.data && ev.data.message) || "Não consegui responder agora.";
          }
        }
      }

      if (buffer.trim()) {
        var tail = parseSSEBlock(buffer);
        if (tail && tail.event === "done") donePayload = tail.data;
        if (tail && tail.event === "error") streamError = tail.data && tail.data.message;
      }

      if (streamError) {
        showError(slot, streamError);
      } else if (donePayload) {
        if (clearForm) clearForm.hidden = false;
        setPresence(false, "Respondendo…");
        await revealReply(slot, donePayload);
      } else {
        showError(slot, "A resposta terminou antes do esperado. Tente novamente.");
      }
    } catch (_) {
      showError(slot, "Sem resposta do servidor. Verifique sua conexão e tente novamente.");
    } finally {
      busy = false;
      sendBtn.disabled = false;
      form.classList.remove("is-sending");
      setPresence(false, "Pronta para organizar");
      input.focus();
    }
  }

  form.addEventListener("submit", function (ev) {
    ev.preventDefault();
    sendMessage(input.value);
  });

  input.addEventListener("input", autoSize);

  input.addEventListener("keydown", function (ev) {
    if (ev.key === "Enter" && !ev.shiftKey && !ev.isComposing) {
      ev.preventDefault();
      sendMessage(input.value);
    }
  });

  document.addEventListener("click", function (ev) {
    var target = ev.target && ev.target.closest ? ev.target.closest("[data-prompt], [data-prefill]") : null;
    if (!target) return;
    var prompt = target.getAttribute("data-prompt");
    if (prompt) {
      sendMessage(prompt);
      return;
    }
    var prefill = target.getAttribute("data-prefill");
    if (prefill !== null) {
      input.value = prefill;
      autoSize();
      input.focus();
      input.setSelectionRange(prefill.length, prefill.length);
    }
  });

  scrollBottom(true);
  autoSize();
})();
