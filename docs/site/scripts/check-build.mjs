import assert from 'node:assert/strict';
import {readdirSync, readFileSync, existsSync, statSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import {versionState} from './version.cjs';

const siteDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const build = path.join(siteDir, 'build');
const state = versionState(siteDir);
const base = process.env.DOCS_BASE_URL || '/';
function files(dir) {
  return readdirSync(dir, {withFileTypes: true}).flatMap(entry => entry.isDirectory() ? files(path.join(dir, entry.name)) : [path.join(dir, entry.name)]);
}
const all = files(build);
const html = all.filter(name => name.endsWith('.html'));
assert(html.length >= 20, 'Expected the complete manual, home, versions, search and 404 pages');
assert(existsSync(path.join(build, 'docs', state.currentPath, 'index.html')), 'Current docs must use their versioned URL');
for (const version of state.released) assert(existsSync(path.join(build, 'docs', version, 'index.html')), `Missing archived docs ${version}`);
const versionsHtml = readFileSync(path.join(build, 'versions', 'index.html'), 'utf8');
for (const version of state.released) {
  assert(
    versionsHtml.includes(`<strong>v${version}</strong>`),
    `Versions page must display released version ${version} with consistent 'v' prefix (v${version})`,
  );
  assert(
    !versionsHtml.includes(`<strong>${version}</strong>`),
    `Versions page displayed bare '${version}' without 'v' prefix`,
  );
}
const isStableUnfrozenRelease = !state.released.includes(state.productVersion) && !state.productVersion.includes('-');
if (isStableUnfrozenRelease) {
  const devLabelsByLocale = [
    [path.join(build, 'versions', 'index.html'), '開發中版本的使用指南'],
    [path.join(build, 'en', 'versions', 'index.html'), 'Guide for the in-development version'],
    [path.join(build, 'ja-JP', 'versions', 'index.html'), '開発中バージョンの利用ガイド'],
  ];
  for (const [verPage, forbiddenDevText] of devLabelsByLocale) {
    assert(
      !readFileSync(verPage, 'utf8').includes(forbiddenDevText),
      `Stable release ${state.productVersion} must not be labeled as in-development on ${verPage}`,
    );
  }
}

// Fail-closed multi-locale UI & version dropdown parity checks.
for (const locale of ['en', 'ja-JP']) {
  const docsI18nDir = path.join(siteDir, 'i18n', locale, 'docusaurus-plugin-content-docs');
  for (const entry of readdirSync(docsI18nDir)) {
    if (!entry.endsWith('.json')) continue;
    const json = JSON.parse(readFileSync(path.join(docsI18nDir, entry), 'utf8'));
    assert(
      !('version.label' in json),
      `i18n/${locale}/docusaurus-plugin-content-docs/${entry} must not override version.label (breaks consistent vX.Y.Z labels across locales)`,
    );
  }
}
const expectedDropdownByLocale = {
  '': {
    allVersions: '所有文件版本',
    page: path.join(build, 'docs', state.currentPath, 'index.html'),
  },
  en: {
    allVersions: 'All versions',
    page: path.join(build, 'en', 'docs', state.currentPath, 'index.html'),
  },
  'ja-JP': {
    allVersions: 'すべてのバージョン',
    page: path.join(build, 'ja-JP', 'docs', state.currentPath, 'index.html'),
  },
};
const expectedVersionLabels = [state.currentLabel, ...state.released.map(v => `v${v}`)];
for (const [localeDir, cfg] of Object.entries(expectedDropdownByLocale)) {
  const docHtml = readFileSync(cfg.page, 'utf8');
  const dropdownLinks = [...docHtml.matchAll(/dropdown__link[^>]*>([^<]+)</g)].map(m => m[1]);
  const expectedPrefix = [...expectedVersionLabels, cfg.allVersions];
  assert.deepEqual(
    dropdownLinks.slice(0, expectedPrefix.length),
    expectedPrefix,
    `Locale '${localeDir || 'zh-Hant'}' version dropdown mismatch: got ${JSON.stringify(dropdownLinks.slice(0, expectedPrefix.length))}, expected ${JSON.stringify(expectedPrefix)}`,
  );
}
const stripCodeAndScripts = text =>
  text
    .replace(/<(?:script|style|pre|code)\b[^>]*>[\s\S]*?<\/(?:script|style|pre|code)>/g, ' ')
    .replace(/<[^>]+>/g, ' ');
for (const file of html) {
  const rel = path.relative(build, file).replaceAll(path.sep, '/');
  if (rel.startsWith('en/') && !rel.startsWith('en/docs/0.1.0/')) {
    const visible = stripCodeAndScripts(readFileSync(file, 'utf8'));
    const cjk = [...visible.matchAll(/[\u4e00-\u9fff\u3040-\u30ff]+/g)]
      .map(m => m[0])
      .filter(tok => tok !== '繁體中文' && tok !== '日本語');
    assert.equal(cjk.length, 0, `Untranslated CJK text leaked into English page ${rel}: ${cjk.slice(0, 5).join(', ')}`);
  }
  if (rel.startsWith('ja-JP/') && !rel.startsWith('ja-JP/docs/0.1.0/')) {
    const visible = stripCodeAndScripts(readFileSync(file, 'utf8'));
    for (const leakedZh of ['所有文件版本', '應用開發指南', '開始使用', '循序教學', '基礎功能', '資料存取', '身分與多租戶', 'HTTP 與 Web', '安全、身分與多租戶', '事件與即時通訊', '平台服務', '多租戶與組織', 'AI、工具與 MCP', '值物件', '資料庫 Adapter', 'OIDC Server（登入與授權）', '參考與疑難排解', '開發中']) {
      assert(!visible.includes(leakedZh), `Traditional Chinese UI text '${leakedZh}' leaked into Japanese page ${rel}`);
    }
  }
}
assert(existsSync(path.join(build, '404.html')), 'Missing static 404 page');
const manifest = JSON.parse(readFileSync(path.join(build, 'version-manifest.json'), 'utf8'));
assert.deepEqual(manifest, state, 'Build metadata differs from VERSION');
const indexes = all.filter(name => /search-index.*\.json$/.test(name));
assert(indexes.length > 0, 'Missing local search index');
assert(indexes.some(name => readFileSync(name, 'utf8').includes('Required')), 'Search must index manual content');

// Verify AI-friendly llms.txt, llms-full.txt, and clean per-page Markdown mirrors across all locales.
const siteOrigin = (process.env.DOCS_URL || 'http://localhost:18088').replace(/\/$/, '');
const expectedLlmsVersion = `v${state.lastVersion === 'current' ? state.productVersion : state.lastVersion}`;
let llmsMarkdownPages = 0;
for (const localeDir of ['', 'en', 'ja-JP']) {
  const dir = localeDir ? path.join(build, localeDir) : build;
  const llmsPath = path.join(dir, 'llms.txt');
  const llmsFullPath = path.join(dir, 'llms-full.txt');
  assert(existsSync(llmsPath), `Missing llms.txt for locale '${localeDir || 'zh-Hant'}'`);
  assert(existsSync(llmsFullPath), `Missing llms-full.txt for locale '${localeDir || 'zh-Hant'}'`);
  const llmsText = readFileSync(llmsPath, 'utf8');
  const llmsFullText = readFileSync(llmsFullPath, 'utf8');
  assert(llmsText.includes(`# panGOlin Framework (${expectedLlmsVersion})`), `llms.txt version mismatch in ${llmsPath}`);
  assert(llmsFullText.includes('package main') && llmsFullText.includes('app.Run'), `llms-full.txt must inline Go snippets in ${llmsFullPath}`);
  assert(!llmsFullText.includes('import CodeBlock') && !llmsFullText.includes('<CodeBlock') && !llmsFullText.includes('<Tabs'), `llms-full.txt must not retain raw MDX JSX in ${llmsFullPath}`);
  assert(!/\]\([^)#]+\.mdx(?:#[^)]+)?\)/.test(llmsFullText), `llms-full.txt must rewrite .mdx links to .md mirrors in ${llmsFullPath}`);
  for (const match of llmsText.matchAll(/\]\((https?:\/\/[^)]+)\)/g)) {
    const linkUrl = new URL(match[1]);
    if (linkUrl.origin !== siteOrigin) continue;
    assert(linkUrl.pathname.startsWith(base), `llms.txt link escapes base path: ${match[1]}`);
    const rel = decodeURIComponent(linkUrl.pathname.slice(base.length));
    const target = path.resolve(build, rel);
    assert(target.startsWith(build + path.sep) && existsSync(target), `Broken llms.txt link in ${llmsPath}: ${match[1]}`);
    if (rel.endsWith('.md')) {
      llmsMarkdownPages++;
      const mdBody = readFileSync(target, 'utf8');
      assert(!/\]\([^)#]+\.mdx(?:#[^)]+)?\)/.test(mdBody), `Markdown mirror must not contain .mdx links: ${rel}`);
      for (const mLink of mdBody.matchAll(/\]\((https?:\/\/[^)#]+)(?:#[^)]+)?\)/g)) {
        const u = new URL(mLink[1]);
        if (u.origin !== siteOrigin || !u.pathname.startsWith(base)) continue;
        const mRel = decodeURIComponent(u.pathname.slice(base.length));
        const mTarget = path.resolve(build, mRel);
        assert(mTarget.startsWith(build + path.sep) && existsSync(mTarget), `Broken markdown mirror link in ${rel}: ${mLink[1]}`);
      }
    }
  }
}
assert(llmsMarkdownPages >= 150, `Expected clean Markdown mirrors across all 3 locales, got ${llmsMarkdownPages}`);
let links = 0;
for (const file of html) {
  const source = readFileSync(file, 'utf8');
  const route = path.relative(build, file).replaceAll(path.sep, '/').replace(/index\.html$/, '');
  for (const match of source.matchAll(/\bhref=(?:"([^"]+)"|'([^']+)'|([^\s>]+))/g)) {
    const raw = match[1] ?? match[2] ?? match[3];
    const href = raw.replaceAll('&amp;', '&');
    if (/^(?:https?:|mailto:|tel:|data:|javascript:)/i.test(href)) continue;
    const url = new URL(href, `http://docs.local${base}${route}`);
    if (!url.pathname.startsWith(base)) throw new Error(`Link escapes base path in ${route}: ${href}`);
    const relative = decodeURIComponent(url.pathname.slice(base.length));
    const candidate = path.resolve(build, relative);
    assert(candidate === build || candidate.startsWith(build + path.sep), 'Link escapes build directory');
    let target = existsSync(candidate) && statSync(candidate).isDirectory() ? path.join(candidate, 'index.html') : candidate;
    if (!existsSync(target) && /(?:^|\/)404\/?$/.test(relative)) {
      const html404 = path.resolve(build, relative.replace(/\/$/, '') + '.html');
      if (existsSync(html404)) target = html404;
    }
    assert(existsSync(target), `Broken static link in ${route}: ${href}`);
    if (url.hash && target.endsWith('.html')) {
      const id = decodeURIComponent(url.hash.slice(1));
      const targetHtml = readFileSync(target, 'utf8');
      const hasId = targetHtml.includes(`id="${id}"`) || targetHtml.includes(`id='${id}'`) || targetHtml.includes(`id=${id} `) || targetHtml.includes(`id=${id}>`);
      assert(hasId, `Broken anchor in ${route}: ${href}`);
    }
    links++;
  }
}
console.log(`Static checks passed: ${html.length} pages, ${links} internal links, ${indexes.length} local search indexes, ${llmsMarkdownPages} llms markdown mirrors, Framework ${state.productVersion}.`);
