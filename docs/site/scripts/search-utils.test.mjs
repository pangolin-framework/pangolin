import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import test from 'node:test';
import jieba from '@node-rs/jieba';
import {
  buildZhDictIndex,
  cutZhWordsFast,
  buildOptimizedQueries,
  windowContentMatch,
  LruCache,
} from '../src/theme/search/searchEngine.mjs';

const siteDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const dictPath = path.join(siteDir, 'scripts/zh-hant-dict.txt');

test('zh-hant-dict.txt is well-formed, deduplicated, and improves Traditional Chinese segmentation', () => {
  const rawBuf = readFileSync(dictPath);
  const raw = rawBuf.toString('utf8');
  assert(!raw.includes('\r'), 'Dictionary must use LF line endings');
  assert(raw.endsWith('\n'), 'Dictionary must end with a newline');
  const lines = raw.slice(0, -1).split('\n');

  assert(lines.length >= 200, `Expected at least 200 dictionary entries, got ${lines.length}`);
  const seen = new Set();
  for (const line of lines) {
    assert(line.length > 0, 'Dictionary must not contain blank lines');
    assert(!line.startsWith('#'), `Dictionary must not contain comment lines (jieba loadDict panics): ${line}`);
    const parts = line.split(/\s+/);
    assert.equal(parts.length, 3, `Invalid dict entry format: ${line}`);
    const [word, freq, pos] = parts;
    assert(word.length >= 2, `Expected multi-character word: ${line}`);
    assert(/^\d+$/.test(freq) && Number(freq) > 0, `Invalid frequency: ${line}`);
    assert(/^[a-z]+$/.test(pos), `Invalid POS tag: ${line}`);
    assert(!seen.has(word), `Duplicate dictionary word: ${word}`);
    seen.add(word);
  }

  jieba.loadDict(rawBuf);
  const expectedSegments = [
    ['資料庫交易', ['資料庫', '交易']],
    ['多組織權限控制', ['多組織', '權限控制']],
    ['設定模組上限', ['設定', '模組', '上限']],
    ['依賴注入', ['依賴注入']],
    ['工作單元', ['工作單元']],
  ];
  for (const [phrase, expectedTokens] of expectedSegments) {
    const tokens = jieba.cut(phrase);
    assert.deepEqual(
      tokens,
      expectedTokens,
      `Unexpected segmentation for "${phrase}": got ${JSON.stringify(tokens)}`,
    );
  }
});

test('buildZhDictIndex and cutZhWordsFast preserve ordering and stay bounded on long CJK input', () => {
  const dict = ['多租戶', '多', '資料庫', '資料', '交易', '多組織', '組織', '權限', '存取控制', '控制', '設定', '模組', '上限', '依賴注入', '工作單元', '事件', '發布', '訂閱'];
  const index = buildZhDictIndex(dict);

  const exactFirst = cutZhWordsFast('多組織權限存取控制', index);
  assert(exactFirst.length > 0, 'Expected matches for 多組織權限存取控制');
  assert.deepEqual(
    exactFirst[0].map((item) => item.value),
    ['多組織', '權限', '存取控制'],
  );
  assert(
    exactFirst[0].every((item) => !item.trailing),
    `Expected exact tokens without trailing flag, got ${JSON.stringify(exactFirst[0])}`,
  );

  const exact = cutZhWordsFast('資料庫交易', index);
  assert(exact.length > 0, 'Expected matches for 資料庫交易');
  assert.deepEqual(
    exact[0].map((item) => item.value),
    ['資料庫', '交易'],
  );

  const prefix = cutZhWordsFast('資料', index);
  assert(prefix.some((term) => term.length === 1 && term[0].value === '資料' && !term[0].trailing));

  const trailingPrefix = cutZhWordsFast('多組', index);
  assert(
    trailingPrefix.some((term) => term.length === 1 && term[0].value === '多組' && term[0].trailing),
    `Expected trailing prefix match for 多組, got ${JSON.stringify(trailingPrefix)}`,
  );

  const denseInput = '資料庫交易多組織權限控制設定模組上限依賴注入工作單元事件發布訂閱';
  const start = performance.now();
  const bounded = cutZhWordsFast(denseInput, index);
  const elapsed = performance.now() - start;
  assert(bounded.length > 0 && bounded.length <= 12, `Expected bounded term count, got ${bounded.length}`);
  assert(elapsed < 20, `Expected cutZhWordsFast to finish < 20ms, took ${elapsed.toFixed(2)}ms`);
});

test('buildOptimizedQueries deduplicates queries and restricts fuzzy matching to ASCII >= 4 chars', () => {
  const index = buildZhDictIndex(['資料庫', '交易', '多組織', '權限', '權']);
  const cjkQueries = buildOptimizedQueries(['資料庫交易'], index, {
    fuzzyMatchingDistance: 1,
  });
  assert(cjkQueries.length > 0);
  const signatures = new Set();
  for (const query of cjkQueries) {
    const sig = query.term.map((t) => `${t.value}\0${t.wildcard}\0${t.editDistance || 0}`).join('\x01');
    assert(!signatures.has(sig), `Duplicate query signature found: ${sig}`);
    signatures.add(sig);
    for (const clause of query.term) {
      assert.equal(clause.editDistance, undefined, `CJK token must not receive editDistance: ${clause.value}`);
    }
  }

  for (const ascii of ['ceili', 'setings']) {
    const queries = buildOptimizedQueries([ascii], index, {
      fuzzyMatchingDistance: 1,
    });
    assert(
      queries.some((q) => q.term.some((clause) => clause.editDistance === 1)),
      `Expected fuzzy editDistance=1 query for ASCII token "${ascii}"`,
    );
    assert(queries.some((q) => q.isPrimary), 'Expected primary exact/wildcard queries');
    assert(queries.some((q) => !q.isPrimary), 'Expected non-primary fuzzy queries');
  }

  const shortAscii = buildOptimizedQueries(['mcp'], index, {
    fuzzyMatchingDistance: 1,
  });
  assert(
    shortAscii.every((q) => q.term.every((clause) => !clause.editDistance)),
    'Short ASCII token (< 4 chars) must not receive fuzzy editDistance',
  );
});

test('windowContentMatch slices long content around earliest match and remaps positions without mutation', () => {
  const shortDoc = {i: 1, t: 'short text with Required token'};
  const shortMeta = {requir: {t: {position: [[16, 8]]}}};
  const shortRes = windowContentMatch(shortDoc, shortMeta, 500);
  assert.equal(shortRes.document, shortDoc);
  assert.equal(shortRes.metadata, shortMeta);

  const longPrefix = 'A'.repeat(4500);
  const needle = 'PolicyResolver';
  const longMiddle = 'B'.repeat(20);
  const secondNeedle = 'Ceiling';
  const longSuffix = 'C'.repeat(5500);
  const fullText = longPrefix + needle + longMiddle + secondNeedle + longSuffix;
  const firstPos = longPrefix.length;
  const secondPos = firstPos + needle.length + longMiddle.length;
  const longDoc = {i: 2, t: fullText};
  const longMeta = {
    policyresolv: {t: {position: [[firstPos, needle.length]]}},
    ceil: {t: {position: [[secondPos, secondNeedle.length], [9900, 7]]}},
    emptyterm: {t: {position: [[9800, 4]]}},
  };

  const result = windowContentMatch(longDoc, longMeta, 500);
  assert.notEqual(result.document, longDoc);
  assert(result.document.t.length <= 502, `Expected sliced length <= 502, got ${result.document.t.length}`);
  assert(result.document.t.startsWith('…') && result.document.t.endsWith('…'));

  const [newStart, newLen] = result.metadata.policyresolv.t.position[0];
  assert.equal(result.document.t.slice(newStart, newStart + newLen), needle);
  const [newStart2, newLen2] = result.metadata.ceil.t.position[0];
  assert.equal(result.document.t.slice(newStart2, newStart2 + newLen2), secondNeedle);
  assert.equal(result.metadata.ceil.t.position.length, 1, 'Out-of-window position should be dropped');
  assert.equal(result.metadata.emptyterm, undefined, 'Term with no in-window positions should be dropped');

  // Verify input was not mutated
  assert.equal(longDoc.t.length, fullText.length);
  assert.equal(longMeta.policyresolv.t.position[0][0], firstPos);
  assert.equal(longMeta.ceil.t.position.length, 2);

  // Empty/missing metadata leaves long document untouched
  const noPos = windowContentMatch(longDoc, {}, 500);
  assert.equal(noPos.document, longDoc);
  assert.deepEqual(noPos.metadata, {});
});

test('LruCache refreshes recency and evicts least recently used entry', () => {
  const lru = new LruCache(2);
  lru.set('a', 1);
  lru.set('b', 2);
  assert.equal(lru.get('a'), 1); // 'a' becomes most recently used
  lru.set('c', 3); // evicts 'b'
  assert.equal(lru.get('b'), undefined);
  assert.equal(lru.get('a'), 1);
  assert.equal(lru.get('c'), 3);
});
