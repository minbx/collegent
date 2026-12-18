// Use the existing TypeScript dev dependency, without adding a test bundler.
const fs = require("node:fs");
const path = require("node:path");
const ts = require("typescript");
const cache = new Map();
const options = { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.ReactJSX };

// The interface language is read once from localStorage (src/i18n): tests see the Chinese source text, whatever
// language the machine running them uses.
if (typeof globalThis.localStorage === "undefined") {
  const store = new Map([["lang", "zh"]]);
  globalThis.localStorage = { getItem: (k) => store.get(k) ?? null, setItem: (k, v) => store.set(k, String(v)), removeItem: (k) => store.delete(k) };
}

/** A relative import as a file: name.ts, name.tsx, or name/index.ts. */
function resolveLocal(dir, name) {
  const base = path.resolve(dir, name);
  for (const f of [base, `${base}.ts`, `${base}.tsx`, path.join(base, "index.ts")]) {
    if (fs.existsSync(f) && fs.statSync(f).isFile()) return f;
  }
  return `${base}.ts`;
}

function loadTypescript(file) {
  file = path.resolve(file);
  if (cache.has(file)) return cache.get(file).exports;
  const mod = { exports: {} };
  cache.set(file, mod);
  const code = ts.transpileModule(fs.readFileSync(file, "utf8"), { compilerOptions: options }).outputText;
  const localRequire = (name) => name.startsWith(".") ? loadTypescript(resolveLocal(path.dirname(file), name)) : require(name);
  new Function("require", "module", "exports", code)(localRequire, mod, mod.exports);
  return mod.exports;
}

// Exercise the real private conversion/enrichment functions, not copied test implementations.
function loadDeclaration(file, name, bindings = {}) {
  const source = ts.createSourceFile(file, fs.readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  const declaration = source.statements.find((node) => ts.isFunctionDeclaration(node) && node.name?.text === name);
  if (!declaration) throw new Error(`Missing function ${name} in ${file}`);
  const printed = ts.createPrinter().printNode(ts.EmitHint.Unspecified, declaration, source);
  const code = ts.transpileModule(`${printed}\nmodule.exports = ${name};`, { compilerOptions: options }).outputText;
  const mod = { exports: {} };
  new Function("module", "exports", ...Object.keys(bindings), code)(mod, mod.exports, ...Object.values(bindings));
  return mod.exports;
}

module.exports = { loadTypescript, loadDeclaration };
