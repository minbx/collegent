const assert = require("node:assert/strict");
const test = require("node:test");
const { check } = require("./i18n-keys.cjs");
const { loadTypescript } = require("./load-typescript.cjs");

test("every interface text has an English and a Japanese entry with the same placeholders", () => {
  const r = check();
  assert.deepEqual(r.dynamic, [], "tr() keys must be string literals so they can be collected");
  for (const lang of ["en", "ja"]) {
    assert.deepEqual(r[lang].missing, [], `${lang}.ts lacks these keys`);
    assert.deepEqual(r[lang].unused, [], `${lang}.ts has entries no code uses`);
    assert.deepEqual(r[lang].placeholders, [], `${lang}.ts entries whose {placeholders} differ from the key`);
  }
});

test("the browser's languages pick the interface language", () => {
  const { fromBrowser, fill } = loadTypescript(`${__dirname}/../src/i18n/index.ts`);
  assert.equal(fromBrowser(["zh-TW", "en"]), "zh");
  assert.equal(fromBrowser(["ja-JP"]), "ja");
  assert.equal(fromBrowser(["fr-FR", "en-GB"]), "en");
  assert.equal(fromBrowser(["de"]), "en");
  assert.equal(fill("{n} 个，{x}", { n: 3 }), "3 个，{x}");
});

test("server errors come back in Chinese or Japanese, with their variable parts", () => {
  const { serverText } = loadTypescript(`${__dirname}/../src/i18n/server.ts`);
  assert.equal(serverText("Project not found", "zh"), "项目不存在");
  assert.equal(serverText("Project not found", "ja"), "プロジェクトが見つかりません");
  assert.equal(serverText('Wallet "红队" is frozen and cannot send', "zh"), "钱包「红队」已冻结，不能转出");
  assert.equal(serverText("The %s contract", "zh"), "The %s contract", "unknown messages are left alone");
  // an argument order that differs between the languages
  assert.equal(serverText("The decimals of USDC on chain base must be between 0 and 36", "zh"), "链 base 的 USDC 小数位应在 0 到 36 之间");
  // a known message inside another one
  assert.equal(serverText("Cannot import: There is no SKILL.md at the top level", "ja"), "インポートできません：ルートに SKILL.md がありません");
});
