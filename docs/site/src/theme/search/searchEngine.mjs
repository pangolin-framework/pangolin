const MAX_TERMS = 12;
const HALF_MAX_TERMS = MAX_TERMS / 2;
const ASCII_TOKEN_RE = /^[a-z0-9_]+$/;
const CJK_RE = /\p{Unified_Ideograph}/u;

/**
 * Group zhDictionary terms by first character and sort each bucket by descending length.
 *
 * @param {string[]} zhDictionary
 * @returns {Map<string, string[]>}
 */
export function buildZhDictIndex(zhDictionary) {
  const index = new Map();
  const seen = new Set();
  for (const term of zhDictionary) {
    if (!term || seen.has(term)) {
      continue;
    }
    seen.add(term);
    const key = term[0];
    let bucket = index.get(key);
    if (!bucket) {
      bucket = [];
      index.set(key, bucket);
    }
    bucket.push(term);
  }
  for (const bucket of index.values()) {
    bucket.sort((a, b) => b.length - a.length);
  }
  return index;
}

/**
 * Fast dictionary-indexed Chinese word segmentation with bounded search budget.
 * Mirrors upstream cutZhWords ordering: fewest misses first, then fewest tokens.
 *
 * @param {string} token
 * @param {Map<string, string[]>} dictIndex
 * @param {{maxTerms?: number, maxVisited?: number, maxWrapped?: number}} [options]
 * @returns {Array<Array<{value: string, trailing?: boolean}>>}
 */
export function cutZhWordsFast(token, dictIndex, options = {}) {
  const {
    maxTerms = MAX_TERMS,
    maxVisited = 256,
    maxWrapped = 64,
  } = options;

  const wrappedTerms = [];
  let visited = 0;

  function greedyFallback(input) {
    const term = [];
    let pos = 0;
    let missed = 0;
    while (pos < input.length && term.length < maxTerms) {
      const candidates = dictIndex.get(input[pos]) || [];
      let matchedWord = null;
      let trailing = false;
      let bestPrefixLen = 0;
      for (const word of candidates) {
        if (input.startsWith(word, pos)) {
          matchedWord = word;
          trailing = false;
          break;
        }
        const maxPrefix = Math.min(word.length - 1, input.length - pos);
        for (let len = maxPrefix; len > bestPrefixLen; len -= 1) {
          if (input.startsWith(word.slice(0, len), pos)) {
            bestPrefixLen = len;
            matchedWord = word.slice(0, len);
            trailing = true;
            break;
          }
        }
      }
      if (matchedWord) {
        term.push(trailing ? {value: matchedWord, trailing: true} : {value: matchedWord});
        pos += matchedWord.length;
      } else {
        missed += 1;
        pos += 1;
      }
    }
    if (term.length > 0) {
      wrappedTerms.push({missed, term});
    }
  }

  function cut(subToken, carry) {
    if (visited >= maxVisited || wrappedTerms.length >= maxWrapped) {
      return;
    }
    visited += 1;

    if (subToken.length === 0) {
      if (carry.term.length > 0) {
        wrappedTerms.push(carry);
      }
      return;
    }

    const candidates = dictIndex.get(subToken[0]) || [];
    const exactLengths = new Set();
    let matched = false;

    // Pass 1: explore exact matches first (longest-first) so prefixes like "多*" never starve "多組織".
    for (const words of candidates) {
      if (visited >= maxVisited || wrappedTerms.length >= maxWrapped) {
        return;
      }
      if (subToken.startsWith(words)) {
        exactLengths.add(words.length);
        const nextCarry = {
          missed: carry.missed,
          term: carry.term.concat({value: words}),
        };
        if (subToken.length > words.length) {
          cut(subToken.slice(words.length), nextCarry);
        } else {
          wrappedTerms.push(nextCarry);
        }
        matched = true;
      }
    }

    // Pass 2: explore trailing prefix matches (longest-first), skipping exact or duplicate prefix lengths.
    const matchedPrefixLens = new Set();
    for (const words of candidates) {
      if (visited >= maxVisited || wrappedTerms.length >= maxWrapped) {
        return;
      }
      const upper = Math.min(words.length - 1, subToken.length);
      for (let lastIndex = upper; lastIndex >= 1; lastIndex -= 1) {
        if (exactLengths.has(lastIndex) || matchedPrefixLens.has(lastIndex)) {
          continue;
        }
        const subWords = words.slice(0, lastIndex);
        if (subToken.startsWith(subWords)) {
          matchedPrefixLens.add(lastIndex);
          const nextCarry = {
            missed: carry.missed,
            term: carry.term.concat({value: subWords, trailing: true}),
          };
          if (subToken.length > lastIndex) {
            cut(subToken.slice(lastIndex), nextCarry);
          } else {
            wrappedTerms.push(nextCarry);
          }
          matched = true;
          break;
        }
      }
    }

    if (!matched) {
      cut(subToken.slice(1), {
        missed: carry.missed + 1,
        term: carry.term,
      });
    }
  }

  cut(token, {missed: 0, term: []});

  if (wrappedTerms.length === 0) {
    greedyFallback(token);
  }

  return wrappedTerms
    .sort((a, b) => {
      const aMissed = a.missed > 0 ? 1 : 0;
      const bMissed = b.missed > 0 ? 1 : 0;
      if (aMissed !== bMissed) {
        return aMissed - bMissed;
      }
      return a.term.length - b.term.length;
    })
    .slice(0, maxTerms)
    .map((item) => item.term);
}

/**
 * Build deduplicated Lunr query descriptors with ASCII-only fuzzy matching.
 * Marks exact / trailing-wildcard queries from primary terms with `isPrimary: true`.
 *
 * @param {string[]} rawTokens
 * @param {Map<string, string[]>} dictIndex
 * @param {object} [options]
 * @returns {Array<{tokens: string[], term: Array<{value: string, presence: number, wildcard: number, editDistance?: number}>, isPrimary: boolean}>}
 */
export function buildOptimizedQueries(rawTokens, dictIndex, options = {}) {
  const {
    stopWordPipelines = [],
    fuzzyMatchingDistance = 1,
    presenceRequired = 2,
    wildcardNone = 0,
    wildcardTrailing = 2,
    wildcardBoth = 3,
  } = options;

  const tokenTerms = rawTokens
    .map((token) => (CJK_RE.test(token) ? cutZhWordsFast(token, dictIndex) : [{value: token}]))
    .filter((group) => group.length > 0)
    .slice(0, MAX_TERMS);

  if (tokenTerms.length === 0) {
    return [
      {
        tokens: rawTokens,
        isPrimary: true,
        term: rawTokens.map((value) => ({
          value,
          presence: presenceRequired,
          wildcard: wildcardBoth,
        })),
      },
    ];
  }

  const multiple = tokenTerms.filter((group) => group.length > 1);
  let termsProduct = 1;
  let overflowed = false;
  for (const group of multiple) {
    if (overflowed) {
      group.splice(1);
    } else {
      if (group.length > HALF_MAX_TERMS) {
        group.splice(HALF_MAX_TERMS);
      }
      const product = termsProduct * group.length;
      if (product >= MAX_TERMS) {
        if (product > MAX_TERMS) {
          const max = Math.floor(MAX_TERMS / termsProduct);
          group.splice(max);
          termsProduct = max * termsProduct;
        } else {
          termsProduct = product;
        }
        if (termsProduct > HALF_MAX_TERMS) {
          overflowed = true;
        }
      } else {
        termsProduct = product;
      }
    }
  }

  const terms = [];
  function combine(index, carry) {
    if (index === tokenTerms.length || carry.length >= MAX_TERMS) {
      if (carry.length > 0) {
        terms.push(carry.slice(0, MAX_TERMS));
      }
      return;
    }
    for (const item of tokenTerms[index]) {
      combine(index + 1, carry.concat(item));
    }
  }
  combine(0, []);

  if (terms.length === 0) {
    return [
      {
        tokens: rawTokens,
        isPrimary: true,
        term: rawTokens.map((value) => ({
          value,
          presence: presenceRequired,
          wildcard: wildcardBoth,
        })),
      },
    ];
  }

  // Clone last item so `maybeTyping` does not mutate shared token objects across combinations.
  for (let i = 0; i < terms.length; i += 1) {
    const term = terms[i].slice();
    const last = term.length - 1;
    term[last] = {...term[last], maybeTyping: true};
    terms[i] = term;
  }

  let refinedTerms;
  if (stopWordPipelines.length > 0) {
    const pipe = (term) => stopWordPipelines.reduce((acc, fn) => acc.filter((item) => fn(item.value)), term);
    refinedTerms = [];
    const newTerms = [];
    for (const term of terms) {
      const filteredTerm = pipe(term);
      refinedTerms.push(filteredTerm);
      if (filteredTerm.length < term.length && filteredTerm.length > 0) {
        newTerms.push(filteredTerm);
      }
    }
    terms.push(...newTerms);
  } else {
    refinedTerms = terms.slice();
  }

  const extraTerms = [];
  for (const term of refinedTerms) {
    if (term.length > 2) {
      for (let i = term.length - 1; i >= 0; i -= 1) {
        extraTerms.push(term.slice(0, i).concat(term.slice(i + 1)));
      }
    }
  }

  function isFuzzyEligible(value, editDistance) {
    return editDistance > 0 && value.length >= 4 && value.length > editDistance && ASCII_TOKEN_RE.test(value);
  }

  function termsToQueries(termList, editDistance, maybeTyping, isPrimary) {
    const out = [];
    for (const term of termList) {
      if (term.length === 0) {
        continue;
      }
      const clauses = term.map((item) => {
        const trailing = maybeTyping ? item.trailing || item.maybeTyping : item.trailing;
        const clause = {
          value: item.value,
          presence: presenceRequired,
          wildcard: trailing ? wildcardTrailing : wildcardNone,
        };
        if (isFuzzyEligible(item.value, editDistance)) {
          clause.editDistance = editDistance;
        }
        return clause;
      });
      if (editDistance > 0 && clauses.every((clause) => !clause.editDistance)) {
        continue;
      }
      out.push({
        tokens: term.map((item) => item.value),
        term: clauses,
        isPrimary,
      });
    }
    return out;
  }

  function getQueriesMaybeTyping(termList, editDistance, isPrimary) {
    const exact = termsToQueries(termList, editDistance, false, isPrimary);
    const typingCandidates = termList.filter((term) => {
      if (term.length === 0) {
        return false;
      }
      const last = term[term.length - 1];
      return !last.trailing && last.maybeTyping;
    });
    const typing = termsToQueries(typingCandidates, editDistance, true, isPrimary);
    return exact.concat(typing);
  }

  const distance = Math.max(0, fuzzyMatchingDistance);
  const rawQueries = [];
  for (let d = 0; d <= distance; d += 1) {
    rawQueries.push(...getQueriesMaybeTyping(terms, d, d === 0));
  }
  for (let d = 0; d <= distance; d += 1) {
    rawQueries.push(...getQueriesMaybeTyping(extraTerms, d, false));
  }

  const deduped = [];
  const seen = new Set();
  for (const query of rawQueries) {
    const sig = query.term
      .map((clause) => `${clause.value}\0${clause.wildcard}\0${clause.editDistance || 0}`)
      .join('\x01');
    if (seen.has(sig)) {
      continue;
    }
    seen.add(sig);
    deduped.push(query);
  }
  return deduped;
}

/**
 * Slice long content document text around its earliest match and remap metadata positions.
 * Returns original references untouched when no slicing is needed or no valid position exists.
 *
 * @param {object} document
 * @param {object} metadata
 * @param {number} [maxWindow=500]
 * @returns {{document: object, metadata: object}}
 */
export function windowContentMatch(document, metadata, maxWindow = 500) {
  if (!document || typeof document.t !== 'string' || document.t.length <= maxWindow || !metadata) {
    return {document, metadata};
  }

  let firstStart = Infinity;
  let firstLen = 0;
  for (const entry of Object.values(metadata)) {
    const positions = entry?.t?.position;
    if (!Array.isArray(positions)) {
      continue;
    }
    for (const pos of positions) {
      if (Array.isArray(pos) && pos.length >= 2 && pos[0] >= 0 && pos[1] >= 0 && pos[0] < firstStart) {
        firstStart = pos[0];
        firstLen = pos[1];
      }
    }
  }

  if (!Number.isFinite(firstStart)) {
    return {document, metadata};
  }

  const text = document.t;
  const half = Math.floor(maxWindow / 2);
  let winStart = Math.max(0, firstStart - half);
  const winEnd = Math.min(text.length, Math.max(firstStart + firstLen, winStart + maxWindow));
  if (winEnd - winStart < maxWindow) {
    winStart = Math.max(0, winEnd - maxWindow);
  }

  const prefix = winStart > 0 ? '…' : '';
  const suffix = winEnd < text.length ? '…' : '';
  const prefixShift = prefix.length;
  const sliced = prefix + text.slice(winStart, winEnd) + suffix;

  const nextMetadata = {};
  for (const [term, entry] of Object.entries(metadata)) {
    const positions = entry?.t?.position;
    if (!Array.isArray(positions)) {
      continue;
    }
    const remapped = [];
    for (const pos of positions) {
      if (Array.isArray(pos) && pos.length >= 2 && pos[0] >= winStart && pos[0] + pos[1] <= winEnd) {
        remapped.push([pos[0] - winStart + prefixShift, pos[1]]);
      }
    }
    if (remapped.length > 0) {
      nextMetadata[term] = {
        ...entry,
        t: {
          ...entry.t,
          position: remapped,
        },
      };
    }
  }

  return {
    document: {...document, t: sliced},
    metadata: nextMetadata,
  };
}

/**
 * Simple insertion-order LRU cache backed by Map.
 */
export class LruCache {
  constructor(maxSize = 64) {
    this.maxSize = maxSize;
    this.map = new Map();
  }

  get(key) {
    if (!this.map.has(key)) {
      return undefined;
    }
    const value = this.map.get(key);
    this.map.delete(key);
    this.map.set(key, value);
    return value;
  }

  set(key, value) {
    if (this.map.has(key)) {
      this.map.delete(key);
    } else if (this.map.size >= this.maxSize) {
      const oldestKey = this.map.keys().next().value;
      this.map.delete(oldestKey);
    }
    this.map.set(key, value);
  }
}
