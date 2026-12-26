// Run from the repository root with Node and Go. Refuse to mix in existing files.
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { join } from "node:path";

const out = process.argv[2] || "bin/pages";
const web = "internal/httpapi/web";
const goRoot = execFileSync("go", ["env", "GOROOT"], { encoding: "utf8" }).trim();
mkdirSync(join(out, ".."), { recursive: true });
mkdirSync(out);
execFileSync("go", ["build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w",
  "-o", join(out, "demo.wasm"), "./cmd/demo-wasm"], {
  env: { ...process.env, GOOS: "js", GOARCH: "wasm", CGO_ENABLED: "0" },
  stdio: "inherit",
});
const wasm = join(out, "demo.wasm");
writeFileSync(join(out, "demo.bin"), gzipSync(readFileSync(wasm), { level: 9 }));
unlinkSync(wasm);
for (const name of ["app.js", "theme.js", "app.css", "usage.js"])
  copyFileSync(join(web, name), join(out, name));
copyFileSync("cmd/demo-wasm/browser.js", join(out, "browser.js"));
copyFileSync(join(goRoot, "lib/wasm/wasm_exec.js"), join(out, "wasm_exec.js"));
copyFileSync(join(goRoot, "LICENSE"), join(out, "GO-LICENSE.txt"));
const html = readFileSync(join(web, "index.html"), "utf8")
  .replace('<body>', '<body data-demo="true" data-browser="true">')
  .replaceAll('src="/', 'src="./').replaceAll('href="/', 'href="./')
  .replace('<script src="./app.js"', `<script src="./wasm_exec.js" defer></script>
    <script src="./browser.js" defer></script>
    <script src="./app.js"`)
  .replace('<meta charset="utf-8" />', `<meta charset="utf-8" />
    <meta http-equiv="Content-Security-Policy" content="default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; img-src 'self' data:; base-uri 'none'; form-action 'none'; object-src 'none'" />`)
  .replace("DocMind — работа с документами", "DocMind — демо в браузере");
if (!html.includes('data-browser="true"') || !html.includes('./browser.js'))
  throw new Error("Unexpected workspace template");
writeFileSync(join(out, "index.html"), html);
writeFileSync(join(out, ".nojekyll"), "");
