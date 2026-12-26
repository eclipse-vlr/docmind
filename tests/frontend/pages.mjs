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
for (let i = 1; i < 30; i++) assert.equal((await ask()).status, 200);
assert.equal((await ask()).status, 429);
console.log("Demo package passed");
