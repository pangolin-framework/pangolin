import assert from 'node:assert/strict';
import {mkdtempSync, mkdirSync, writeFileSync, readFileSync} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {parseFrontmatter, transformMdxToMarkdown, generateLlmsArtifacts} from './llms.cjs';

test('transformMdxToMarkdown expands CodeBlock snippets and strips Tabs while preserving fenced code', () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), 'pangolin-llms-'));
  mkdirSync(path.join(dir, '_snippets'), {recursive: true});
  mkdirSync(path.join(dir, 'getting-started'), {recursive: true});
  writeFileSync(path.join(dir, '_snippets', 'hello.go'), 'package main\n\nfunc main() {}\n');
  const docPath = path.join(dir, 'getting-started', 'quickstart.mdx');
  const raw = [
    '---',
    'title: Quickstart',
    'description: First module',
    '---',
    '',
    "import CodeBlock from '@theme/CodeBlock';",
    "import Tabs from '@theme/Tabs';",
    "import TabItem from '@theme/TabItem';",
    "import source from '../_snippets/hello.go';",
    '',
    'Intro text.',
    '',
    '<CodeBlock language="go" title="main.go">{source}</CodeBlock>',
    '',
    '<Tabs groupId="os">',
    '<TabItem value="bash" label="Linux / macOS">',
    '',
    '```bash',
    'go run .',
    '```',
    '',
    '</TabItem>',
    '</Tabs>',
    '',
    '```go',
    'import "fmt"',
    '```',
  ].join('\n');

  const {meta, body} = parseFrontmatter(raw);
  assert.equal(meta.title, 'Quickstart');
  assert.equal(meta.description, 'First module');

  const md = transformMdxToMarkdown(body, docPath);
  assert(!md.includes('import CodeBlock'));
  assert(!md.includes('<CodeBlock'));
  assert(!md.includes('<Tabs'));
  assert(!md.includes('<TabItem'));
  assert(md.includes('```go title="main.go"\npackage main\n\nfunc main() {}\n```'));
  assert(md.includes('**Linux / macOS**'));
  assert(md.includes('```go\nimport "fmt"\n```'));
});

test('generateLlmsArtifacts emits llms.txt, llms-full.txt, and per-page markdown mirrors', () => {
  const root = mkdtempSync(path.join(os.tmpdir(), 'pangolin-llms-site-'));
  const siteDir = path.join(root, 'site');
  const outDir = path.join(root, 'build', 'en');
  mkdirSync(path.join(siteDir, 'i18n', 'en', 'docusaurus-plugin-content-docs', 'current', 'guides'), {recursive: true});
  mkdirSync(outDir, {recursive: true});

  writeFileSync(
    path.join(siteDir, 'sidebars.js'),
    "module.exports = {manual: ['intro', {type: 'category', label: '開始使用', items: ['guides/setup']}]};\n",
  );
  writeFileSync(
    path.join(siteDir, 'i18n', 'en', 'docusaurus-plugin-content-docs', 'current.json'),
    JSON.stringify({'sidebar.manual.category.開始使用': {message: 'Getting Started'}}),
  );
  writeFileSync(
    path.join(siteDir, 'i18n', 'en', 'docusaurus-plugin-content-docs', 'current', 'intro.md'),
    '---\ntitle: Guide Home\nslug: /\ndescription: Entry page\n---\n\nWelcome! See [Setup](guides/setup.mdx#install).\n',
  );
  writeFileSync(
    path.join(siteDir, 'i18n', 'en', 'docusaurus-plugin-content-docs', 'current', 'guides', 'setup.mdx'),
    '---\ntitle: Setup\ndescription: Install steps\n---\n\nRun `go get`. Back to [Home](../intro.md).\n',
  );

  const res = generateLlmsArtifacts({
    siteDir,
    outDir,
    locale: 'en',
    defaultLocale: 'zh-Hant',
    locales: ['zh-Hant', 'en', 'ja-JP'],
    siteUrl: 'https://pangolin-framework.github.io',
    baseUrl: '/pangolin/en/',
    rootBaseUrl: '/pangolin/',
    version: {productVersion: '0.2.0', currentPath: '0.2.0', lastVersion: 'current', released: ['0.1.0']},
  });

  assert.equal(res.docCount, 2);
  const llms = readFileSync(path.join(outDir, 'llms.txt'), 'utf8');
  assert(llms.includes('# panGOlin Framework (v0.2.0)'));
  assert(llms.includes('## Getting Started'));
  assert(llms.includes('https://pangolin-framework.github.io/pangolin/en/llms-full.txt'));
  assert(llms.includes('https://pangolin-framework.github.io/pangolin/llms.txt'));
  assert(llms.includes('https://pangolin-framework.github.io/pangolin/en/docs/0.2.0/intro.md'));
  assert(llms.includes('https://pangolin-framework.github.io/pangolin/en/docs/0.2.0/guides/setup.md'));

  const introMd = readFileSync(path.join(outDir, 'docs', '0.2.0', 'intro.md'), 'utf8');
  assert(introMd.includes('[Setup](https://pangolin-framework.github.io/pangolin/en/docs/0.2.0/guides/setup.md#install)'));
  assert(!introMd.includes('.mdx'));

  const setupMd = readFileSync(path.join(outDir, 'docs', '0.2.0', 'guides', 'setup.md'), 'utf8');
  assert(setupMd.includes('# Setup'));
  assert(setupMd.includes('Run `go get`.'));
  assert(setupMd.includes('[Home](https://pangolin-framework.github.io/pangolin/en/docs/0.2.0/intro.md)'));

  const llmsFull = readFileSync(path.join(outDir, 'llms-full.txt'), 'utf8');
  assert(llmsFull.includes('# Guide Home'));
  assert(llmsFull.includes('# Setup'));
  assert(llmsFull.includes('[Setup](https://pangolin-framework.github.io/pangolin/en/docs/0.2.0/guides/setup.md#install)'));
  assert(!llmsFull.includes('.mdx'));
});
