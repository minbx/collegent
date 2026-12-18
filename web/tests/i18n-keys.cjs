// Lists the interface text keys: the first argument of every tr("…") and trNode("…") call in src, in source order.
//   node tests/i18n-keys.cjs           prints keys missing from en.ts / ja.ts and entries no code uses
//   node tests/i18n-keys.cjs --json    prints every key with where it is used, as JSON
// i18n.test.cjs runs the same check (npm test).
const fs = require("node:fs");
const path = require("node:path");
const ts = require("typescript");

const SRC = path.join(__dirname, "..", "src");

function sourceFiles(dir = SRC) {
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = path.join(dir, e.name);
    if (e.isDirectory()) return e.name === "gen" ? [] : sourceFiles(p);
    return /\.tsx?$/.test(e.name) && !e.name.endsWith(".d.ts") ? [p] : [];
  });
}

/** Every key with the places it is used, in first-use order; and calls whose key is not a plain string. */
function collect() {
  const keys = new Map();
  const dynamic = [];
  for (const file of sourceFiles()) {
    if (file.includes(`${path.sep}i18n${path.sep}`)) continue;
    const sf = ts.createSourceFile(file, fs.readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true,
      file.endsWith(".tsx") ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
    const visit = (n) => {
      if (ts.isCallExpression(n) && ts.isIdentifier(n.expression) && (n.expression.text === "tr" || n.expression.text === "trNode")) {
        const a = n.arguments[0];
        const where = `${path.relative(SRC, file)}:${sf.getLineAndCharacterOfPosition(n.getStart(sf)).line + 1}`;
        if (a && (ts.isStringLiteral(a) || ts.isNoSubstitutionTemplateLiteral(a))) {
          if (!keys.has(a.text)) keys.set(a.text, []);
          keys.get(a.text).push(where);
        } else dynamic.push(where);
      }
      ts.forEachChild(n, visit);
    };
    visit(sf);
  }
  return { keys, dynamic };
}

/** A dictionary file's entries, read from its object literal. */
function dictionary(lang) {
  const file = path.join(SRC, "i18n", `${lang}.ts`);
  const sf = ts.createSourceFile(file, fs.readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TS);
  const out = new Map();
  const visit = (n) => {
    if (ts.isPropertyAssignment(n) && (ts.isStringLiteral(n.name) || ts.isIdentifier(n.name))) {
      const v = n.initializer;
      if (ts.isStringLiteral(v) || ts.isNoSubstitutionTemplateLiteral(v)) out.set(n.name.text, v.text);
    }
    ts.forEachChild(n, visit);
  };
  visit(sf);
  return out;
}

const placeholders = (s) => [...s.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort().join(",");

/** Problems per language: keys missing, entries unused, and entries whose placeholders differ from the key's. */
function check() {
  const { keys, dynamic } = collect();
  const out = { keys: keys.size, dynamic };
  for (const lang of ["en", "ja"]) {
    const d = dictionary(lang);
    out[lang] = {
      missing: [...keys.keys()].filter((k) => !d.has(k)),
      unused: [...d.keys()].filter((k) => !keys.has(k)),
      placeholders: [...d].filter(([k, v]) => keys.has(k) && placeholders(k) !== placeholders(v)).map(([k]) => k),
    };
  }
  return out;
}

module.exports = { collect, dictionary, check };

if (require.main === module) {
  if (process.argv.includes("--json")) {
    const { keys } = collect();
    console.log(JSON.stringify([...keys].map(([k, w]) => ({ key: k, used: w })), null, 1));
  } else {
    const r = check();
    console.log(`${r.keys} keys${r.dynamic.length ? `; calls without a literal key: ${r.dynamic.join(", ")}` : ""}`);
    for (const lang of ["en", "ja"]) {
      const x = r[lang];
      console.log(`${lang}: ${x.missing.length} missing, ${x.unused.length} unused, ${x.placeholders.length} with other placeholders`);
      for (const k of x.placeholders) console.log(`  placeholders differ: ${k}`);
    }
  }
}
