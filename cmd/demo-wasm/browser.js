"use strict";

// Only the WASM binary is fetched. Questions never leave this page.
const demoReady = (async () => {
  const go = new Go();
  const result = await fetch("./demo.bin");
  if (!result.ok) throw new Error("Missing demo.bin");
  const bytes = result.body.pipeThrough(new DecompressionStream("gzip"));
  const { instance } = await WebAssembly.instantiate(
    await new Response(bytes).arrayBuffer(), go.importObject,
  );
  void go.run(instance);
  if (typeof globalThis.docmindRequest !== "function") throw new Error("Demo unavailable");
})();

async function browserDemoRequest(url, options) {
  await demoReady;
  options.signal?.throwIfAborted();
  const reply = globalThis.docmindRequest(
    options.method || "GET", url, options.body || "", options.headers?.Accept || "",
  );
  return new Response(reply.body, {
    status: reply.status,
    headers: { "Content-Type": reply.type },
  });
}
