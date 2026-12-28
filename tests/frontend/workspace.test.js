"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const script = fs.readFileSync(
  path.join(__dirname, "../../internal/httpapi/web/app.js"),
  "utf8",
);

// Model only the DOM operations used by the workspace. Removing a focused
// element drops focus, so replacing rows cannot accidentally pass focus tests.
function browser(fetchResponse, model, manageUsers = false) {
  const document = { hidden: false, activeElement: null };
  class Element {
    constructor(tag = "div", className = "") {
      this.tagName = tag;
      this.className = className;
      this.children = [];
      this.dataset = {};
      this.events = new Map();
      this.value = "";
      this.textContent = "";
      this.checked = false;
      this.disabled = false;
      this.hidden = false;
      this.classList = { add() {}, remove() {}, toggle() {} };
    }
    addEventListener(type, fn) {
      this.events.set(type, fn);
    }
    emit(type, event = {}) {
      return this.events.get(type)?.(event);
    }
    setAttribute() {}
    querySelectorAll() { return []; }
    showModal() { this.open = true; }
    close() { this.open = false; this.onclose?.(); }
    select() { this.focus(); }
    contains(node) {
      return (
        this === node || this.children.some((child) => child.contains(node))
      );
    }
    focus() {
      document.activeElement = this;
    }
    remove() {
      if (this.contains(document.activeElement)) document.activeElement = null;
      if (this.parent) {
        this.parent.children.splice(this.parent.children.indexOf(this), 1);
        this.parent = null;
      }
    }
    append(...children) {
      for (const child of children) {
        if (child.tagName === "fragment") this.append(...[...child.children]);
        else this.insertBefore(child, null);
      }
    }
    insertBefore(child, before) {
      if (child === before) return;
      child.remove();
      const index = before
        ? this.children.indexOf(before)
        : this.children.length;
      this.children.splice(index, 0, child);
      child.parent = this;
    }
    replaceChildren(...children) {
      for (const child of [...this.children]) child.remove();
      this.append(...children);
    }
    querySelector(selector) {
      for (const child of this.children) {
        const matches = selector.startsWith(".")
          ? child.className.split(" ").includes(selector.slice(1))
          : child.tagName === selector;
        if (matches) return child;
        const nested = child.querySelector(selector);
        if (nested) return nested;
      }
      return null;
    }
  }
  const nodes = new Map();
  const element = (id) => {
    if (!nodes.has(id)) nodes.set(id, new Element());
    return nodes.get(id);
  };
  element("manage-users").hidden = true;
  element("document-template").content = {
    cloneNode() {
      const fragment = new Element("fragment");
      const row = new Element("article", "document");
      row.append(
        new Element("input"),
        new Element("strong"),
        new Element("small"),
        new Element("span", "file-icon"),
        new Element("button", "delete"),
      );
      fragment.append(row);
      return fragment;
    },
  };
  document.getElementById = element;
  document.createElement = (tag) => new Element(tag);
  const intervals = new Map();
  const requests = [];
  let reloads = 0;
  const ready = { status: "ready", model, account: manageUsers ? "owner" : "anna", manage_users: manageUsers };
  const context = vm.createContext({
    document,
    location: { reload: () => reloads++ },
    navigator: {},
    AbortController,
    AbortSignal,
    TextEncoder,
    TextDecoder,
    FormData: class extends Map {
      append(key, value) {
        this.set(key, value);
      }
    },
    confirm: () => true,
    setInterval: (fn, ms) => intervals.set(ms, fn),
    fetch: async (url, options) => {
      if (url === "/readyz") return response({ ...ready });
      requests.push({ url, options });
      return fetchResponse(url, options);
    },
  });
  vm.runInContext(script, context);
  return {
    document,
    element,
    requests,
    ready,
    reloads: () => reloads,
    reconnect: () => vm.runInContext("connection()", context),
    stream: (body) => {
      context.body = body;
      return vm.runInContext('readAnswerStream(body, "Вопрос")', context);
    },
    poll: () => intervals.get(3000)(),
    upload: (file) => {
      context.file = file;
      return vm.runInContext("upload(file)", context);
    },
    refresh: () => vm.runInContext("loadDocuments()", context),
    rows: () =>
      element("documents").children.filter((e) => e.tagName === "article"),
  };
}

test("model label covers mixed billing and missing configuration", async () => {
  for (const [paid_search, paid_answer, expected] of [
    [undefined, undefined, "Условия оплаты неизвестны"],
    [false, false, "AI · Бесплатно"],
    [true, false, "AI · Платно: поиск"],
    [false, true, "AI · Платно: ответ"],
    [true, true, "AI · Платно: поиск и ответ"],
  ]) {
    const ui = browser(() => response({ documents: [] }), {
      name: "AI",
      paid_search,
      paid_answer,
    });
    await new Promise(setImmediate);
    assert.equal(ui.element("model-info").textContent, expected);
  }
});

test("stream shows partial UTF-8 text and requires a final record", async () => {
  const ui = browser(() => response({ documents: [] }));
  const bytes = new TextEncoder().encode(
    JSON.stringify({ type: "text", text: "ёж" }) + "\n",
  );
  let controller;
  const result = ui.stream(
    new ReadableStream({
      start(c) {
        controller = c;
      },
    }),
  );
  controller.enqueue(bytes.slice(0, -5));
  controller.enqueue(bytes.slice(-5));
  await new Promise(setImmediate);
  assert.equal(ui.element("answer").textContent, "ёж");
  assert.equal(ui.element("copy").disabled, true);
  controller.close();
  await assert.rejects(result, /не завершён/);
  assert.match(ui.element("answer-title").textContent, /Незавершённый/);
});

test("losing owner access clears the visible key and reloads the workspace", async () => {
  const ui = browser((url) => {
    if (url === "/api/v1/users") return response([]);
    if (url === "/api/v1/users/anna") return response({ key: "issued" });
    return page(url, []);
  }, undefined, true);
  await new Promise(setImmediate);
  const el = ui.element;
  el("manage-users").onclick();
  await new Promise(setImmediate);
  el("user-name").value = "anna";
  el("new-user").onsubmit({ preventDefault() {} });
  await new Promise(setImmediate);
  await ui.reconnect();
  assert.equal(ui.reloads(), 0);
  assert.equal(el("user-secret").value, "issued");
  ui.ready.manage_users = false;
  await ui.reconnect();
  assert.equal(el("user-secret").value, "");
  assert.equal(el("manage-users").hidden, true);
  assert.equal(el("users").open, false);
  assert.equal(ui.reloads(), 1);
});

test("switching between libraries reloads even when neither user is an owner", async () => {
  const ui = browser((url) => page(url, []));
  await new Promise(setImmediate);
  await ui.reconnect();
  assert.equal(ui.reloads(), 0);
  ui.ready.account = "boris";
  await ui.reconnect();
  assert.equal(ui.reloads(), 1);
});

test("user rotation errors identify the missing account", async () => {
  const ui = browser((url) => {
    if (url === "/api/v1/users") return response([{ name: "anna", active: true }]);
    if (url === "/api/v1/users/anna") return response({ error: { code: "not_found" } }, 404);
    return page(url, []);
  }, undefined, true);
  await new Promise(setImmediate);
  ui.element("manage-users").onclick();
  await new Promise(setImmediate);
  await ui.element("users-list").querySelector("button").onclick();
  assert.match(ui.element("users-status").textContent, /Пользователь не найден/);
});

test("closing the account dialog invalidates late keys, including after reopening", async () => {
  const delayed = deferred();
  let requests = 0;
  const ui = browser((url, options) => {
    if (url === "/api/v1/users") return response([]);
    if (url === "/api/v1/users/anna") {
      assert.equal(options.headers["X-DocMind-Admin"], "1");
      return ++requests === 1 ? delayed.promise : response({ key: "new" });
    }
    return page(url, []);
  }, undefined, true);
  await new Promise(setImmediate);
  const el = ui.element;
  const open = () => el("manage-users").onclick();
  const close = () => {
    el("users").open = false;
    el("users").onclose();
  };
  const submit = () => {
    el("user-name").value = "anna";
    el("new-user").onsubmit({ preventDefault() {} });
  };
  open();
  await new Promise(setImmediate);
  submit();
  close();
  open();
  delayed.resolve(response({ key: "stale" }));
  await new Promise(setImmediate);
  assert.equal(el("user-secret").value, "");
  assert.equal(el("user-secret").hidden, true);
  submit();
  await new Promise(setImmediate);
  assert.equal(el("user-secret").value, "new");
  close();
  assert.equal(el("user-secret").value, "");
});

function response(body, status = 200) {
  return { ok: status < 400, status, json: async () => body };
}

function documentRecord(id, status = "ready") {
  return {
    id: String(id),
    original_name: `${id}.txt`,
    mime_type: "text/plain",
    size_bytes: 10,
    status,
  };
}

function page(url, documents) {
  const params = new URL(url, "http://localhost").searchParams;
  const limit = Number(params.get("limit"));
  const offset = Number(params.get("offset"));
  assert.ok(limit >= 1 && limit <= 100, "API page size exceeded");
  return response({
    items: documents.slice(offset, offset + limit),
    limit,
    offset,
  });
}

function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}

async function until(condition) {
  for (let attempt = 0; attempt < 30; attempt++) {
    if (condition()) return;
    await new Promise(setImmediate);
  }
  assert.ok(condition(), "expected browser state was not reached");
}

test("Markdown is distinguished from plain text in the document list", async () => {
  const docs = [documentRecord("a"), { ...documentRecord("b"), original_name: "schedule.md" }];
  const ui = browser((url) => page(url, docs));
  await until(() => ui.rows().length === 2);
  assert.deepEqual(ui.rows().map(row => row.querySelector(".file-icon").textContent), ["TXT", "MD"]);
});

test("load more reaches documents beyond the first 100", async () => {
  const documents = Array.from({ length: 125 }, (_, i) => documentRecord(i));
  const ui = browser((url) => page(url, documents));
  await until(() => ui.rows().length === 20);
  const selected = ui.rows()[0].querySelector("input");
  selected.checked = true;
  selected.emit("change");
  for (let click = 0; click < 10 && !ui.element("more").hidden; click++) {
    ui.element("more").emit("click");
    await until(() => !ui.element("refresh").disabled);
  }
  assert.equal(ui.rows().length, 125);
  assert.equal(
    new Set(ui.rows().map((row) => row.querySelector("strong").textContent))
      .size,
    125,
  );
  assert.ok(ui.rows()[0].querySelector("input").checked);
  assert.ok(ui.element("more").hidden);
  assert.ok(
    ui.requests.some(
      ({ url }) =>
        Number(new URL(url, "http://localhost").searchParams.get("offset")) > 0,
    ),
  );
});

test("upload waits for a fresh list after an already running GET", async () => {
  const oldList = deferred(),
    newList = deferred();
  let gets = 0;
  const ui = browser((url, options) => {
    if (options.method === "POST")
      return response({ id: "uploaded", status: "queued" }, 202);
    return ++gets === 1 ? oldList.promise : newList.promise;
  });
  let completed = false;
  const uploading = ui.upload({ size: 10 }).then(() => {
    completed = true;
  });
  await until(() =>
    ui.requests.some(({ options }) => options.method === "POST"),
  );
  await new Promise(setImmediate);
  assert.equal(completed, false, "upload refresh was discarded");
  oldList.resolve(response({ items: [] }));
  await until(() => gets === 2);
  assert.equal(completed, false, "upload did not wait for its refresh");
  newList.resolve(response({ items: [documentRecord("uploaded", "queued")] }));
  await uploading;
  assert.equal(ui.rows().length, 1);
  assert.equal(
    ui.rows()[0].querySelector("strong").textContent,
    "uploaded.txt",
  );
});

test("delete refresh is retained while a stale GET is running", async () => {
  const documents = [documentRecord("deleted")];
  const stale = deferred();
  let gets = 0;
  const ui = browser((url, options) => {
    if (options.method === "DELETE") {
      documents.length = 0;
      return response(null, 204);
    }
    return ++gets === 2 ? stale.promise : page(url, documents);
  });
  await until(() => ui.rows().length === 1);
  const refreshing = ui.refresh();
  const deleting = ui.rows()[0].querySelector(".delete").emit("click");
  await until(() => documents.length === 0);
  stale.resolve(response({ items: [documentRecord("deleted")] }));
  await Promise.all([refreshing, deleting]);
  assert.equal(ui.rows().length, 0);
  assert.equal(gets, 3);
});

test("progress reflects completed chunks and retry only appears on failure", async () => {
  let doc = documentRecord("id", "processing");
  const ui = browser((url, options) => {
    if (options.method === "POST") {
      assert.equal(url, "/api/v1/documents/id/retry");
      doc = documentRecord("id", "queued");
      return response(null, 204);
    }
    return page(url, [doc]);
  });
  await until(() => ui.rows().length);
  const row = ui.rows()[0];
  assert.doesNotMatch(row.querySelector("small").textContent, /%/);
  Object.assign(doc, { chunks_total: 3, chunks_done: 1 });
  await ui.refresh();
  assert.match(row.querySelector("small").textContent, /1 из 3 \(33%\)/);
  doc = { ...doc, status: "failed", error_message: "Ошибка чтения" };
  await ui.refresh();
  const issue = row.querySelector(".issue");
  assert.equal(issue.hidden, false);
  assert.equal(issue.querySelector("span").textContent, doc.error_message);
  await issue.querySelector("button").emit("click");
  assert.equal(issue.hidden, true);
  assert.match(row.querySelector("small").textContent, /В очереди/);
});

test("polling updates pending documents while preserving checkbox focus and selection", async () => {
  let documents = [
    documentRecord("chosen"),
    documentRecord("pending", "queued"),
  ];
  const ui = browser((url) => page(url, documents));
  await until(() => ui.rows().length === 2);
  const selected = ui.rows()[0].querySelector("input");
  selected.checked = true;
  selected.emit("change");
  selected.focus();
  documents = [documentRecord("chosen"), documentRecord("pending")];
  ui.poll();
  await until(() => !ui.element("refresh").disabled);
  assert.equal(ui.rows()[1].querySelector("input").disabled, false);
  assert.equal(ui.rows()[0].querySelector("input"), selected);
  assert.equal(ui.document.activeElement, selected);
  assert.ok(selected.checked);
});

test("inserting a new document keeps focus on the existing row", async () => {
  let documents = [documentRecord("chosen")];
  const ui = browser((url) => page(url, documents));
  await until(() => ui.rows().length === 1);
  const selected = ui.rows()[0].querySelector("input");
  selected.checked = true;
  selected.emit("change");
  selected.focus();
  documents = [documentRecord("new"), documentRecord("chosen")];
  await ui.refresh();
  assert.equal(ui.rows().length, 2);
  assert.equal(ui.rows()[1].querySelector("input"), selected);
  assert.equal(ui.document.activeElement, selected);
  assert.ok(selected.checked);
});

test("selection shortcut moves focus only on activation and tracks ready files", async () => {
  let documents = [documentRecord("chosen"), documentRecord("other")];
  const ui = browser((url) => page(url, documents));
  await until(() => ui.rows().length === 2);
  assert.ok(ui.element("selection-actions").hidden);
  const selected = ui.rows()[0].querySelector("input");
  selected.focus();
  selected.checked = true;
  selected.emit("change");
  assert.equal(ui.document.activeElement, selected);
  assert.equal(ui.element("selection-actions").hidden, false);
  assert.equal(ui.element("selection-details").hidden, false);
  assert.equal(
    ui.element("selected-documents").children[0].textContent,
    "chosen.txt",
  );
  ui.element("go-to-question").emit("click");
  assert.equal(ui.document.activeElement, ui.element("question"));
  assert.ok(selected.checked);
  documents = [documentRecord("chosen", "processing"), documentRecord("other")];
  await ui.refresh();
  assert.ok(ui.element("selection-actions").hidden);
  assert.ok(ui.element("selection-details").hidden);
  assert.equal(ui.element("selected-documents").children.length, 0);
});

test("a queued refresh still runs when the previous GET fails", async () => {
  const first = deferred();
  let gets = 0;
  const ui = browser((url) =>
    ++gets === 1 ? first.promise : page(url, [documentRecord("retry")]),
  );
  const refreshing = ui.refresh();
  first.reject(new Error("injected network failure"));
  await refreshing;
  assert.equal(ui.rows().length, 1);
  assert.equal(ui.rows()[0].querySelector("strong").textContent, "retry.txt");
  assert.equal(ui.element("refresh").disabled, false);
});

async function questionBrowser(removeStatus = 204) {
  const documents = [documentRecord("a"), documentRecord("b")];
  const questions = [];
  const ui = browser((url, options) => {
    if (url === "/api/v1/questions") {
      const pending = deferred();
      questions.push({ ...pending, signal: options.signal });
      return pending.promise;
    }
    if (options.method === "DELETE") {
      if (removeStatus === 204) documents.shift();
      return response(null, removeStatus);
    }
    return page(url, documents);
  });
  await until(() => ui.rows().length === 2);
  function select(index, checked) {
    const input = ui.rows()[index].querySelector("input");
    input.checked = checked;
    input.emit("change");
  }
  select(0, true);
  return {
    ...ui,
    questions,
    select,
    ask(text) {
      ui.element("question").value = text;
      return ui.element("question-form").emit("submit", { preventDefault() {} });
    },
    remove: () => ui.rows()[0].querySelector(".delete").emit("click"),
  };
}

function answerResponse(id) {
  return response({
    answer: "Ответ " + id,
    sources: [{ document_id: id, snippet: "Цитата " + id }],
  });
}

test("deleting a submitted document discards late JSON despite selection changes", async () => {
  const ui = await questionBrowser();
  const pending = ui.ask("Первый");
  ui.select(0, false);
  ui.select(1, true);
  await ui.remove();
  // The transport deliberately ignores abort.
  ui.questions[0].resolve(answerResponse("a"));
  await pending;
  assert.equal(ui.element("answer").textContent, "");
  assert.equal(ui.element("sources").children.length, 0);
  assert.equal(ui.element("result").hidden, true);
  assert.equal(ui.element("question-status").textContent, "");
  assert.equal(ui.questions[0].signal.aborted, true);
  assert.equal(ui.element("ask").disabled, false);
});

test("late stream chunks cannot overwrite a new question after deletion", async () => {
  const ui = await questionBrowser();
  ui.select(1, true);
  const pending = ui.ask("Первый");
  let stream;
  ui.questions[0].resolve({
    ...response(null),
    headers: { get: () => "application/x-ndjson" },
    body: new ReadableStream({ start(c) { stream = c; } }),
  });
  const send = (event) =>
    stream.enqueue(new TextEncoder().encode(JSON.stringify(event) + "\n"));
  send({ type: "text", text: "Часть" });
  await until(() => ui.element("answer").textContent === "Часть");
  await ui.remove();
  assert.equal(ui.element("answer").textContent, "");
  assert.equal(ui.questions[0].signal.aborted, true);
  const next = ui.ask("Второй");
  const status = ui.element("question-status").textContent;
  send({ type: "text", text: " лишняя" });
  stream.close();
  await pending;
  assert.equal(ui.element("answer-title").textContent, "");
  assert.equal(ui.element("answer").textContent, "");
  assert.equal(ui.element("question-status").textContent, status);
  assert.equal(ui.element("ask").disabled, true);
  ui.questions[1].resolve(answerResponse("b"));
  await next;
  assert.equal(ui.element("answer").textContent, "Ответ b");
  assert.equal(ui.element("sources").children.length, 1);
});

test("failed or unrelated deletion does not cancel the question", async () => {
  for (const status of [500, 204]) {
    const ui = await questionBrowser(status);
    if (status === 204) {
      ui.select(0, false);
      ui.select(1, true);
    }
    const pending = ui.ask("Вопрос");
    const message = ui.element("question-status").textContent;
    await ui.remove();
    assert.equal(ui.questions[0].signal.aborted, false);
    assert.equal(ui.element("question-status").textContent, message);
    ui.questions[0].resolve(answerResponse(status === 204 ? "b" : "a"));
    await pending;
    assert.equal(ui.element("result").hidden, false);
  }
});

test("a cancelled request cannot replace a newer answer or report a late error", async () => {
  for (const fail of [false, true]) {
    const ui = await questionBrowser();
    const first = ui.ask("Первый");
    ui.select(1, true);
    await ui.remove();
    const second = ui.ask("Второй");
    ui.questions[1].resolve(answerResponse("b"));
    await second;
    if (fail) ui.questions[0].reject(new Error("late failure"));
    else ui.questions[0].resolve(answerResponse("a"));
    await first;
    assert.equal(ui.element("answer-title").textContent, "Второй");
    assert.equal(ui.element("answer").textContent, "Ответ b");
    assert.equal(ui.element("sources").querySelector("blockquote").textContent, "Цитата b");
    assert.equal(ui.element("question-status").textContent, "Ответ готов.");
    assert.equal(ui.element("copy").disabled, false);
  }
});

test("deletion clears only a related completed answer", async () => {
  for (const related of [true, false]) {
    const ui = await questionBrowser();
    ui.select(0, related);
    ui.select(1, true);
    const pending = ui.ask("Вопрос");
    ui.questions[0].resolve(answerResponse("b"));
    await pending;
    await ui.remove();
    assert.equal(ui.element("result").hidden, related);
    assert.equal(ui.element("answer").textContent, related ? "" : "Ответ b");
    assert.equal(ui.element("sources").children.length, related ? 0 : 1);
  }
});
