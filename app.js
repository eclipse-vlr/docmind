"use strict";
const $ = (id) => document.getElementById(id);
const demoMode = document.body?.dataset?.demo === "true";
const browserDemo = demoMode && document.body.dataset.browser === "true";
const state = {
  documents: [],
  selected: new Set(),
  rows: new Map(),
  limit: 20,
  hasMore: false,
  loading: null,
  reloadRequested: false,
  activeQuestion: null,
  answerIds: [],
  uploading: false,
};
const statuses = {
  queued: "В очереди",
  processing: "Обрабатывается",
  ready: "Готов",
  failed: "Ошибка обработки",
};
const errors = {
  reserved: "Имя занято или зарезервировано.",
  invalid_name: "Проверьте имя пользователя.",
  demo_limit: "Лимит демо исчерпан. Попробуйте через минуту.",
  not_failed: "Состояние документа изменилось. Обновите список.",
  retry_unavailable: "Не удалось поставить документ в очередь.",
  source_missing: "Файл удалён или индекс изменился. Эта ссылка устарела.",
  budget_exceeded:
    "Недостаточно дневного бюджета для нового запроса. Следующий день учёта начинается в 00:00 UTC.",
  accounting_unavailable:
    "Учёт расходов временно недоступен. Платный запрос не может продолжиться.",
  invalid_question: "Проверьте вопрос и выбранные документы.",
  documents_not_ready: "Дождитесь обработки всех выбранных документов.",
  embedding_model_mismatch: "Нужна переиндексация документов.",
  question_timeout: "Ответ занял слишком много времени. Попробуйте ещё раз.",
  provider_unavailable: "Модель временно недоступна.",
  provider_error: "Модель не смогла подготовить ответ.",
  not_found: "Документ уже удалён.",
  document_not_found: "Один из документов уже удалён.",
  unavailable: "Сервис временно недоступен.",
  service_unavailable: "Сервис занят. Попробуйте ещё раз.",
  file_too_large: "Файл больше 10 MiB.",
  unsupported_format: "Выберите TXT, Markdown, DOCX или PDF.",
};
function feedback(id, message, error = false) {
  $(id).textContent = message;
  $(id).classList.toggle("error", error);
}
async function readAnswerStream(body, question, signal) {
  let pending = "",
    text = "",
    done;
  const reader = body.getReader();
  const decoder = new TextDecoder("utf-8", { fatal: true });
  try {
    while (true) {
      const part = await reader.read();
      signal?.throwIfAborted();
      pending += decoder.decode(part.value, { stream: !part.done });
      const lines = pending.split("\n");
      pending = lines.pop();
      for (const line of lines) {
        const event = JSON.parse(line);
        if (done) throw new Error();
        if (
          event.type === "text" &&
          typeof event.text === "string" &&
          event.text
        ) {
          if (!text) {
            $("answer-title").textContent = question;
            $("result").hidden = false;
            $("empty-answer").hidden = true;
            $("copy").disabled = true;
            feedback("question-status", "Получаем ответ…");
          }
          text += event.text;
          $("answer").textContent = text;
        } else if (
          event.type === "done" &&
          Array.isArray(event.sources) &&
          typeof event.saved === "boolean"
        ) {
          done = event;
        } else throw new Error();
      }
      if (part.done) break;
    }
    if (pending || !done || !text) throw new Error();
    return {
      answer: text,
      sources: done.sources,
      historyFailed: !demoMode && !done.saved,
    };
  } catch {
    await reader.cancel().catch(() => {});
    signal?.throwIfAborted();
    if (text)
      $("answer-title").textContent = "Незавершённый ответ · " + question;
    refreshHistory();
    throw new Error(
      demoMode
        ? "Ответ не завершён. Попробуйте ещё раз."
        : "Передача прервалась. Ответ не завершён. Проверьте историю перед повторным запросом.",
    );
  } finally {
    reader.releaseLock();
  }
}

async function request(url, options = {}, question) {
  let response;
  try {
    const timeout = AbortSignal.timeout(
      url === "/api/v1/questions" ? 200000 : 35000,
    );
    const transport = browserDemo ? browserDemoRequest : fetch;
    response = await transport(url, {
      ...options,
      signal: options.signal
        ? AbortSignal.any([timeout, options.signal])
        : timeout,
    });
  } catch {
    throw new Error(
      "Нет ответа от сервиса. Проверьте соединение и повторите запрос.",
    );
  }
  if (!response.ok) {
    let code;
    try {
      code = (await response.json()).error?.code;
    } catch {}
    if (code === "not_found" && url.startsWith("/api/v1/users/"))
      throw new Error("Пользователь не найден. Обновите список.");
    throw new Error(
      errors[code] ||
        `Запрос не выполнен (${response.status}). Попробуйте ещё раз.`,
    );
  }
  if (response.status === 204) return null;
  if (
    question &&
    response.headers?.get("Content-Type")?.startsWith("application/x-ndjson")
  )
    return readAnswerStream(response.body, question, options.signal);
  const data = await response.json();
  if (response.headers?.get("X-History-Saved") === "false")
    data.historyFailed = true;
  return data;
}
function updateSelection() {
  const count = state.selected.size
    ? `Выбрано: ${state.selected.size} / ${demoMode ? 2 : 20}`
    : "Документы не выбраны";
  if ($("selection-count").textContent !== count)
    $("selection-count").textContent = count;
  $("selection-actions").hidden = !state.selected.size;
  $("selection-details").hidden = !state.selected.size;
  const selected = state.documents
    .filter((doc) => state.selected.has(doc.id))
    .map((doc) => {
      const item = document.createElement("li");
      item.textContent = doc.original_name;
      return item;
    });
  $("selected-documents").replaceChildren(...selected);
  $("ask").disabled =
    !!state.activeQuestion ||
    !state.selected.size ||
    !$("question").value.trim();
}
function documentStage(doc) {
  if (doc.status === "processing") {
    if (!doc.chunks_total) return "Чтение и разбор текста";
    const done = doc.chunks_done || 0;
    return (
      "Индексация · " +
      done +
      " из " +
      doc.chunks_total +
      " (" +
      Math.floor((100 * done) / doc.chunks_total) +
      "%)"
    );
  }
  if (doc.status === "queued" && doc.error_message)
    return doc.error_message.startsWith("Достигнут дневной лимит AI.")
      ? "Ожидание бюджета"
      : "Повтор в очереди";
  return statuses[doc.status] || doc.status;
}

function renderDocuments() {
  const container = $("documents");
  const visible = new Set(state.documents.map((doc) => doc.id));
  for (const [id, row] of state.rows) {
    if (!visible.has(id)) {
      row.remove();
      state.rows.delete(id);
    }
  }
  $("doc-count").textContent = state.documents.length;
  if (!state.documents.length) {
    const p = document.createElement("p");
    p.className = "muted empty-documents";
    p.textContent = "Здесь появятся ваши документы.";
    container.replaceChildren(p);
  } else {
    container.querySelector(".empty-documents")?.remove();
  }
  for (const [index, doc] of state.documents.entries()) {
    let row = state.rows.get(doc.id);
    if (!row) {
      row = createDocumentRow(doc);
      state.rows.set(doc.id, row);
    }
    const input = row.querySelector("input");
    row.querySelector("strong").textContent = doc.original_name;
    row.querySelector("small").textContent =
      `${documentStage(doc)} · ${Math.max(1, Math.round(doc.size_bytes / 1024))} КБ`;
    row.querySelector(".file-icon").textContent =
      doc.mime_type === "application/pdf"
        ? "PDF"
        : doc.mime_type.includes("wordprocessingml")
          ? "DOCX"
          : doc.mime_type === "text/markdown" || /\.md$/i.test(doc.original_name)
            ? "MD"
            : "TXT";
    input.checked = state.selected.has(doc.id);
    input.disabled = doc.status !== "ready";
    const issue = row.querySelector(".issue");
    issue.hidden = !doc.error_message && doc.status !== "failed";
    issue.querySelector("span").textContent =
      doc.error_message || "Не удалось обработать документ.";
    issue.querySelector("button").hidden = doc.status !== "failed";
    row.title =
      doc.status === "failed"
        ? doc.error_message || "Документ не удалось обработать"
        : "";
    // Keep existing controls attached: polling must not steal checkbox focus.
    if (container.children[index] !== row)
      container.insertBefore(row, container.children[index] || null);
  }
  $("more").hidden = !state.hasMore;
  updateSelection();
}

function createDocumentRow(doc) {
  const node = $("document-template").content.cloneNode(true);
  const row = node.querySelector("article"),
    input = row.querySelector("input");
  input.addEventListener("change", () => {
    if (input.checked && state.selected.size >= 20) {
      input.checked = false;
      feedback("upload-status", "Можно выбрать до 20 документов.", true);
      return;
    }
    if (input.checked) state.selected.add(doc.id);
    else state.selected.delete(doc.id);
    updateSelection();
  });
  const issue = document.createElement("div");
  issue.className = "issue";
  const retry = document.createElement("button");
  retry.className = "text-button";
  retry.textContent = "Повторить обработку";
  retry.setAttribute("aria-label", "Повторить обработку " + doc.original_name);
  retry.addEventListener("click", async () => {
    retry.disabled = true;
    try {
      await request("/api/v1/documents/" + doc.id + "/retry", {
        method: "POST",
      });
      feedback("upload-status", "Документ снова в очереди.");
    } catch (e) {
      feedback("upload-status", e.message, true);
    } finally {
      await loadDocuments();
      retry.disabled = false;
    }
  });
  issue.append(document.createElement("span"), retry);
  row.append(issue);
  const del = row.querySelector(".delete");
  del.setAttribute("aria-label", `Удалить ${doc.original_name}`);
  del.addEventListener("click", async () => {
    if (!confirm(`Удалить «${doc.original_name}» и связанные с ним диалоги?`))
      return;
    del.disabled = true;
    try {
      await request(`/api/v1/documents/${doc.id}`, { method: "DELETE" });
      state.selected.delete(doc.id);
      // Use the submitted selection, which can differ from the checkboxes.
      const active = state.activeQuestion;
      if (active?.ids.includes(doc.id)) {
        state.activeQuestion = null;
        active.controller.abort();
      }
      if (state.answerIds.includes(doc.id)) clearAnswer();
      updateSelection();
      refreshHistory();
      await loadDocuments();
      feedback("upload-status", "Документ удалён.");
    } catch (e) {
      feedback("upload-status", e.message, true);
      del.disabled = false;
    }
  });
  return row;
}

function loadDocuments() {
  state.reloadRequested = true;
  if (!state.loading) state.loading = refreshDocuments();
  return state.loading;
}

async function refreshDocuments() {
  $("refresh").disabled = true;
  $("more").disabled = true;
  try {
    do {
      state.reloadRequested = false;
      try {
        const documents = new Map(),
          limit = state.limit;
        let hasMore = false;
        // API pages allow at most 100 records and an offset up to 100000.
        for (let offset = 0; offset < limit && offset <= 100000;) {
          const pageSize = Math.min(100, limit - offset);
          const data = await request(
            `/api/v1/documents?limit=${pageSize}&offset=${offset}`,
          );
          if (state.reloadRequested) break;
          for (const doc of data.items)
            if (!documents.has(doc.id)) documents.set(doc.id, doc);
          hasMore =
            data.items.length === pageSize &&
            (offset < 100000 || pageSize < 100);
          offset += pageSize;
          if (data.items.length < pageSize) break;
        }
        // An upload/delete requested a newer snapshot; discard this response.
        if (state.reloadRequested) continue;
        if (demoMode && !state.documents.length)
          for (const id of documents.keys()) state.selected.add(id);
        state.documents = [...documents.values()];
        state.hasMore = hasMore;
        const ready = new Set(
          state.documents.filter((d) => d.status === "ready").map((d) => d.id),
        );
        for (const id of state.selected)
          if (!ready.has(id)) state.selected.delete(id);
        renderDocuments();
      } catch (e) {
        if (!state.reloadRequested) feedback("upload-status", e.message, true);
      }
    } while (state.reloadRequested);
  } finally {
    state.loading = null;
    $("refresh").disabled = false;
    $("more").disabled = false;
  }
}
async function upload(file) {
  if (!file || state.uploading) return;
  if (file.size > 10 * 1024 * 1024) {
    feedback("upload-status", "Файл больше 10 MiB.", true);
    return;
  }
  state.uploading = true;
  $("file").disabled = true;
  feedback("upload-status", "Загружаем документ…");
  const body = new FormData();
  body.append("file", file);
  try {
    await request("/api/v1/documents", { method: "POST", body });
    feedback(
      "upload-status",
      "Загружен. Выберите документ, когда появится статус «Готов».",
    );
    await loadDocuments();
  } catch (e) {
    feedback("upload-status", e.message, true);
  } finally {
    state.uploading = false;
    $("file").disabled = false;
    $("file").value = "";
  }
}
$("file").addEventListener("change", (e) => upload(e.target.files[0]));
for (const type of ["dragenter", "dragover"])
  $("dropzone").addEventListener(type, (e) => {
    e.preventDefault();
    $("dropzone").classList.add("dragging");
  });
for (const type of ["dragleave", "drop"])
  $("dropzone").addEventListener(type, (e) => {
    e.preventDefault();
    $("dropzone").classList.remove("dragging");
  });
$("dropzone").addEventListener("drop", (e) => upload(e.dataTransfer.files[0]));
$("refresh").addEventListener("click", loadDocuments);
$("more").addEventListener("click", () => {
  if (state.loading || !state.hasMore) return;
  state.limit += 20;
  loadDocuments();
});
$("question").addEventListener("input", updateSelection);
$("go-to-question").addEventListener("click", () => $("question").focus());
$("question").addEventListener("keydown", (e) => {
  if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
    e.preventDefault();
    if (!$("ask").disabled) $("question-form").requestSubmit();
  }
});
$("question-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  if (state.activeQuestion || !state.selected.size) return;
  const question = $("question").value.trim();
  if (!question || new TextEncoder().encode(question).length > 4000) {
    feedback(
      "question-status",
      "Вопрос должен содержать от 1 до 4000 байт UTF-8.",
      true,
    );
    return;
  }
  const ids = [...state.selected],
    names = new Map(state.documents.map((d) => [d.id, d.original_name]));
  const active = { ids, controller: new AbortController() };
  state.activeQuestion = active;
  clearAnswer();
  state.answerIds = ids;
  updateSelection();
  feedback("question-status", "Ищем фрагменты и готовим ответ…");
  try {
    const answer = await request(
      "/api/v1/questions",
      {
        method: "POST",
        signal: active.controller.signal,
        headers: {
          "Content-Type": "application/json",
          Accept: "application/x-ndjson",
        },
        body: JSON.stringify({ question, document_ids: ids }),
      },
      question,
    );
    if (state.activeQuestion !== active) return;
    showAnswer(question, answer, names);
    if (demoMode) {
      $("answer-title").tabIndex = -1;
      $("answer-title").focus();
    }
    refreshHistory();
    feedback(
      "question-status",
      answer.historyFailed
        ? "Ответ готов, но в историю его сохранить не удалось."
        : "Ответ готов.",
      !!answer.historyFailed,
    );
  } catch (e) {
    if (state.activeQuestion === active)
      feedback("question-status", e.message, true);
  } finally {
    if (state.activeQuestion === active) {
      state.activeQuestion = null;
      updateSelection();
    }
  }
});

function clearAnswer() {
  state.answerIds = [];
  $("result").hidden = true;
  $("empty-answer").hidden = false;
  $("answer-title").textContent = "";
  $("answer").textContent = "";
  $("source-count").textContent = "";
  $("copy").disabled = true;
  $("sources").replaceChildren();
  feedback("question-status", "");
}

let readerVersion = 0;
$("reader").addEventListener("close", () => {
  readerVersion++;
  $("reader-body").replaceChildren();
});
async function openSource(source, name) {
  const version = ++readerVersion;
  const body = $("reader-body");
  $("reader-title").textContent = name || source.document_id;
  body.textContent = "Загружаем текст…";
  $("reader").showModal();
  try {
    const parts = await request(
      "/api/v1/documents/" + source.document_id + "/sources/" + source.chunk_id,
    );
    if (version !== readerVersion) return;
    const fragment = document.createDocumentFragment();
    let target;
    for (const [index, part] of parts.entries()) {
      const label = document.createElement("small");
      label.textContent =
        (part.page ? "Страница " + part.page + " · " : "") +
        "Фрагмент " +
        (index + 1) +
        " из " +
        parts.length;
      const text = document.createElement("p");
      if (
        part.chunk_id === source.chunk_id &&
        part.document_id === source.document_id &&
        part.snippet === source.snippet
      ) {
        target = document.createElement("mark");
        target.textContent = part.snippet;
        text.append(target);
      } else text.textContent = part.snippet;
      fragment.append(label, text);
    }
    if (!target) throw new Error(errors.source_missing);
    body.replaceChildren(fragment);
    const box = target.getBoundingClientRect();
    body.scrollTop += box.top - body.getBoundingClientRect().top - 50;
  } catch (error) {
    if (version === readerVersion) body.textContent = error.message;
  }
}

function showAnswer(question, answer, names) {
  $("copy").disabled = false;
  $("answer-title").textContent = question;
  $("answer").textContent = answer.answer;
  $("sources").replaceChildren();
  $("source-count").textContent = `${answer.sources.length} фрагм.`;
  for (const [index, source] of answer.sources.entries()) {
    const details = document.createElement("details"),
      summary = document.createElement("summary"),
      quote = document.createElement("blockquote");
    details.className = "source";
    details.open = true;
    summary.textContent = `${index + 1}. ${names.get(source.document_id) || source.document_id}${source.page ? ` · стр. ${source.page}` : ""}`;
    quote.textContent = source.snippet;
    const view = document.createElement("button");
    view.className = "text-button";
    view.textContent = "Открыть в документе";
    view.addEventListener("click", () =>
      openSource(source, names.get(source.document_id)),
    );
    details.append(summary, quote, view);
    $("sources").append(details);
  }
  if (!answer.sources.length) {
    const p = document.createElement("p");
    p.className = "muted";
    p.textContent = "Подходящих источников для ответа нет.";
    $("sources").append(p);
  }
  $("result").hidden = false;
  $("empty-answer").hidden = true;
}

let historyVersion = 0;
let historyCursor = "";
function refreshHistory() {
  historyVersion++;
  $("history-list").replaceChildren();
  $("history-more").hidden = true;
  if ($("history").open) loadHistory();
}
async function loadHistory(before = "") {
  const version = ++historyVersion;
  const more = $("history-more");
  more.disabled = true;
  feedback("history-status", "Загружаем…");
  try {
    const rows = await request(
      "/api/v1/history" + (before ? "?before=" + before : ""),
    );
    if (version !== historyVersion) return;
    feedback(
      "history-status",
      rows.length || before ? "" : "Сохранённых диалогов пока нет.",
    );
    for (const entry of rows) {
      const row = document.createElement("div");
      row.className = "history-row";
      const open = document.createElement("button");
      open.className = "history-open";
      open.textContent = entry.question;
      const meta = document.createElement("small");
      meta.textContent =
        new Date(entry.created_at).toLocaleString("ru-RU") +
        " · " +
        Object.values(entry.documents).join(", ");
      open.append(meta);
      open.addEventListener("click", () => {
        if (state.activeQuestion) return;
        state.answerIds = Object.keys(entry.documents);
        showAnswer(
          entry.question,
          entry.result,
          new Map(Object.entries(entry.documents)),
        );
        feedback("question-status", "Ответ из истории");
        $("answer-title").tabIndex = -1;
        $("answer-title").focus();
      });
      const remove = document.createElement("button");
      remove.className = "text-button";
      remove.textContent = "Удалить";
      remove.setAttribute(
        "aria-label",
        "Удалить диалог «" + entry.question + "»",
      );
      remove.addEventListener("click", async () => {
        if (!confirm("Удалить диалог из истории?")) return;
        remove.disabled = true;
        try {
          await request("/api/v1/history/" + entry.id, { method: "DELETE" });
          if (!state.activeQuestion) clearAnswer();
          refreshHistory();
        } catch {
          remove.disabled = false;
          feedback("history-status", "Не удалось удалить диалог.", true);
        }
      });
      row.append(open, remove);
      $("history-list").append(row);
    }
    historyCursor = rows.at(-1)?.id || "";
    more.hidden = rows.length < 20;
  } catch {
    if (version === historyVersion)
      feedback(
        "history-status",
        "История недоступна. Откройте её ещё раз.",
        true,
      );
  } finally {
    if (version === historyVersion) more.disabled = false;
  }
}
$("history").addEventListener("toggle", refreshHistory);
$("history-more").addEventListener("click", () => loadHistory(historyCursor));
$("copy").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText($("answer").textContent);
    feedback("question-status", "Ответ скопирован.");
  } catch {
    feedback(
      "question-status",
      "Не удалось скопировать. Выделите текст вручную.",
      true,
    );
  }
});
function setupUsers() {
  const panel = $("users"), list = $("users-list"), key = $("user-secret");
  const status = $("users-status"), input = $("user-name");
  const endpoint = "/api/v1/users";
  if (!$("manage-users").hidden) return;
  let busy = false;
  let generation = 0;
  function clearKey() {
    key.hidden = true;
    key.value = "";
  }
  panel.onclose = () => {
    generation++;
    clearKey();
    input.value = "";
  };
  $("manage-users").hidden = false;
  $("manage-users").onclick = () => {
    panel.showModal();
    update();
  };
  $("new-user").onsubmit = (event) => {
    event.preventDefault();
    update("POST", input.value);
  };
  async function update(method, name) {
    if (busy) return;
    if (method === "DELETE" && !confirm("Отозвать доступ для " + name + "? Документы сохранятся.")) return;
    if (method === "PUT" && !confirm("Выдать новый ключ для " + name + "? Старый ключ перестанет работать.")) return;
    busy = true;
    const opened = generation;
    clearKey();
    if (!method) list.replaceChildren();
    for (const button of panel.querySelectorAll("#new-user button, #users-list button")) button.disabled = true;
    status.textContent = "Загружаем…";
    try {
      if (method) {
        const result = await request(endpoint + "/" + encodeURIComponent(name), {
          method, headers: { "X-DocMind-Admin": "1" },
        });
        if (result && opened === generation && panel.open) {
          input.value = "";
          key.value = result.key;
          key.hidden = false;
          key.select();
          status.textContent = "Сохраните ключ для " + name + ". После закрытия его нельзя посмотреть снова.";
        } else status.textContent = result
          ? "Окно закрыли до выдачи ключа. Создайте новый ключ для " + name + "."
          : "Доступ отозван.";
      }
      const users = await request(endpoint);
      list.replaceChildren();
      if (!method) status.textContent = users.length ? "" : "Пока нет пользователей.";
      for (const user of users) {
        const row = document.createElement("div");
        const label = document.createElement("span");
        label.textContent = user.name + (user.active ? "" : " · доступ закрыт");
        row.append(label);
        for (const action of user.active ? ["PUT", "DELETE"] : ["PUT"]) {
          const button = document.createElement("button");
          button.className = action === "DELETE" ? "text-button revoke" : "text-button";
          button.textContent = action === "DELETE" ? "Отозвать" : user.active ? "Новый ключ" : "Вернуть доступ";
          button.onclick = () => update(action, user.name);
          row.append(button);
        }
        list.append(row);
      }
    } catch (error) {
      status.textContent = (key.hidden ? "" : "Сохраните ключ перед закрытием. ") + error.message;
    } finally {
      for (const button of panel.querySelectorAll("#new-user button, #users-list button")) button.disabled = false;
      busy = false;
    }
  }
}

let workspaceIdentity;
async function connection() {
  try {
    const { model, account, manage_users } = await request("/readyz");
    // Basic Auth may switch identities while a tab still holds the old library.
    const identity = { account, admin: !!manage_users };
    if (
      workspaceIdentity &&
      (identity.account !== workspaceIdentity.account ||
        identity.admin !== workspaceIdentity.admin)
    ) {
      $("manage-users").hidden = true;
      $("user-secret").value = "";
      if ($("users").open) $("users").close();
      location.reload();
      return;
    }
    workspaceIdentity = identity;
    if (manage_users && !demoMode) setupUsers();
    if (account) $("account").textContent = "Библиотека · " + account;
    const paid = [];
    if (model?.paid_search) paid.push("поиск");
    if (model?.paid_answer) paid.push("ответ");
    $("model-info").textContent =
      model?.name &&
      typeof model.paid_search === "boolean" &&
      typeof model.paid_answer === "boolean"
        ? model.name +
          (paid.length ? " · Платно: " + paid.join(" и ") : " · Бесплатно")
        : "Условия оплаты неизвестны";
    $("connection").textContent = "Сервис готов";
    $("connection").classList.add("online");
  } catch {
    $("model-info").textContent = "Условия оплаты неизвестны";
    $("connection").textContent = browserDemo ? "Не удалось загрузить демо. Обновите страницу." : "Нет связи с БД";
    $("connection").classList.remove("online");
  }
}
if (demoMode) {
  $("account").textContent = "Демо";
  $("desk-title").textContent = "Спросите о встрече";
  $("demo-tools").hidden = false;
  $("show-examples").onclick = () => $("recordings").showModal();
  for (const button of $("demo-tools").querySelectorAll("[data-ask]")) {
    button.onclick = () => {
      if (state.activeQuestion) return;
      clearAnswer();
      $("question").value = button.dataset.ask;
      updateSelection();
      $("question").focus();
    };
  }
  $("file").disabled = true;
  $("question").value = "Когда начинается регистрация?";
  document.querySelector(".library-help").textContent =
    "Два вымышленных документа. Выберите один или оба.";
  document.querySelector(".library-note").textContent =
    "Только чтение. Вопросы не сохраняются.";
  document.querySelector(".desk-intro p").textContent =
    browserDemo
      ? "Поиск по словам без вызова модели. Вопросы остаются во вкладке. Лимит — 30 в минуту."
      : "Поиск по словам без вызова модели. До 30 вопросов в минуту на всё демо. Не вводите личные данные.";
  document.querySelector("#empty-answer p").textContent =
    "Попробуйте готовый вопрос или спросите, где находится вход.";
}
loadDocuments();
connection();
setInterval(() => {
  if (
    !document.hidden &&
    !state.loading &&
    state.documents.some(
      (d) => d.status === "queued" || d.status === "processing",
    )
  )
    loadDocuments();
}, 3000);
setInterval(() => {
  if (!document.hidden) connection();
}, 15000);
