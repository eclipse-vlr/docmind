// Run with Node 18+ against the generated static site, without an HTTP server.
import assert from "node:assert/strict";
import { webcrypto } from "node:crypto";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { runInThisContext } from "node:vm";

globalThis.crypto ??= webcrypto;
const root = process.argv[2] || "bin/pages";
const read = (file) => readFileSync(join(root, file));
const html = read("index.html").toString();
assert.match(html, /data-demo="true" data-browser="true"/);
assert.doesNotMatch(html, /(?:src|href)="\//);
globalThis.fetch = async (path) => {
  assert.equal(path, "./demo.bin");
  return new Response(read("demo.bin"));
};
for (const name of ["wasm_exec.js", "browser.js"])
  runInThisContext(read(name).toString(), { filename: name });

const call = (path, method = "GET", data) =>
  globalThis.browserDemoRequest("/api/v1/" + path, { method, body: JSON.stringify(data) });
const { items } = await (await call("documents")).json();
assert.equal(items.length, 2);
assert.equal((await call("documents", "POST")).status, 405);
assert.equal((await call("history")).status, 404);
const ask = () => call("questions", "POST", {
  question: "Когда начинается регистрация?",
  document_ids: items.map((item) => item.id),
});
const answer = await (await ask()).json();
assert.match(answer.answer, /09:30/);
const source = answer.sources[0];
const excerpt = await call("documents/" + source.document_id + "/sources/" + source.chunk_id);
assert.equal(excerpt.status, 200);
assert.match(await excerpt.text(), /09:30/);
// The text search and the recorded Qwen examples must stay independent.
const schedule=items.find(x=>x.original_name==="schedule.md");
const guide=items.find(x=>x.original_name==="visitor-guide.md");
const scenarios = [
  ["Во сколько можно зарегистрироваться?", items, "Регистрация начинается в 09:30.", schedule],
  ["Где находится вход в здание?", items, "Вход в здание — через северные двери.", guide],
  ["Когда заканчивается регистрация?", items],
  ["Что нужно для входа?", items, "Для входа нужен электронный билет.", guide],
  ["Когда и где?", items],
  ["Сколько стоит регистрация?", items],
  ["Какой пароль от Wi-Fi?", items],
  ["Когда начинается регистрация?", [guide]],
  ["Какой билет нужен для входа?", [schedule]],
  ["Какой билет нужен для входа?", [guide], "Для входа нужен электронный билет.", guide],
];
for (const [question, docs, expected, doc] of scenarios) {
  const res = await call("questions", "POST", {question, document_ids: docs.map(d=>d.id)});
  assert.equal(res.status, 200);
  const a = await res.json();
  assert.equal(a.answer, expected ?? "В выбранных документах недостаточно информации для ответа.", question);
  assert.equal(a.sources.length, doc ? 1 : 0);
  if (doc) {
    assert.equal(a.sources[0].document_id, doc.id);
    assert.ok(a.sources[0].snippet.includes(expected));
  }
}
const corpus = JSON.parse(readFileSync("testdata/rag-eval.json", "utf8"));
for (const id of ["conflict", "table", "absent"]) {
  const sample = corpus.find(row=>row.id === id);
  const block = html.split(`data-case="${id}"`)[1].split("</details>")[0];
  for (const text of [sample.question,...sample.documents]) assert.ok(block.includes(text), text);
}
assert.match(html, /Запись локального прогона/);
for (let i = 1 + scenarios.length; i < 30; i++) assert.equal((await ask()).status, 200);
assert.equal((await ask()).status, 429);
console.log("Demo package passed");
