import * as Comlink from "comlink";
import lunr from "lunr";
import {
  searchIndexUrl,
  language,
  removeDefaultStopWordFilter,
  fuzzyMatchingDistance,
} from "@easyops-cn/docusaurus-search-local/dist/client/client/utils/proxiedGeneratedConstants";
import { tokenize } from "@easyops-cn/docusaurus-search-local/dist/client/client/utils/tokenize";
import { SearchDocumentType } from "@easyops-cn/docusaurus-search-local/dist/client/shared/interfaces";
import { sortSearchResults } from "@easyops-cn/docusaurus-search-local/dist/client/client/utils/sortSearchResults";
import { processTreeStatusOfSearchResults } from "@easyops-cn/docusaurus-search-local/dist/client/client/utils/processTreeStatusOfSearchResults";
import {
  buildZhDictIndex,
  buildOptimizedQueries,
  windowContentMatch,
  LruCache,
} from "./searchEngine.mjs";

const PRIMARY_LUNR_BUDGET = 60;
const FALLBACK_LUNR_BUDGET = 45;
const FALLBACK_TIME_BUDGET_MS = 20;
const CONTENT_WINDOW_CHARS = 500;
const QUERY_CACHE_SIZE = 64;

const cache = new Map();

function buildStopWordPipelines() {
  const pipelines = [];
  for (const lang of language) {
    if (lang === "en") {
      if (!removeDefaultStopWordFilter.includes(lang)) {
        pipelines.unshift(lunr.stopWordFilter);
      }
    } else {
      const lunrLang = lunr[lang];
      if (lunrLang?.stopWordFilter && !removeDefaultStopWordFilter.includes(lang)) {
        pipelines.unshift(lunrLang.stopWordFilter);
      }
    }
  }
  return pipelines;
}

export class SearchWorker {
  async fetchIndexes(baseUrl, searchContext) {
    await this.lowLevelFetchIndexes(baseUrl, searchContext);
  }

  async lowLevelFetchIndexes(baseUrl, searchContext) {
    const cacheKey = `${baseUrl}${searchContext}`;
    let promise = cache.get(cacheKey);
    if (!promise) {
      promise = legacyFetchIndexes(baseUrl, searchContext);
      cache.set(cacheKey, promise);
    }
    return promise;
  }

  async search(baseUrl, searchContext, input, limit) {
    const rawTokens = tokenize(input, language);
    if (rawTokens.length === 0) {
      return [];
    }

    const { wrappedIndexes, titleMap, dictIndex, queryCache, stopWordPipelines } =
      await this.lowLevelFetchIndexes(baseUrl, searchContext);

    const cacheKey = `${limit}\0${input.trim().toLowerCase()}`;
    const cached = queryCache.get(cacheKey);
    if (cached !== undefined) {
      return cached;
    }

    const queries = buildOptimizedQueries(rawTokens, dictIndex, {
      stopWordPipelines,
      fuzzyMatchingDistance,
      presenceRequired: lunr.Query.presence.REQUIRED,
      wildcardNone: lunr.Query.wildcard.NONE,
      wildcardTrailing: lunr.Query.wildcard.TRAILING,
      wildcardBoth: lunr.Query.wildcard.LEADING | lunr.Query.wildcard.TRAILING,
    });

    const results = [];
    const seenRefs = new Set();
    let primaryLunrCalls = 0;
    let fallbackLunrCalls = 0;
    let fallbackStartedAt = 0;

    search: for (const { term, tokens, isPrimary } of queries) {
      if (isPrimary) {
        if (primaryLunrCalls >= PRIMARY_LUNR_BUDGET) {
          continue;
        }
      } else {
        if (fallbackStartedAt === 0) {
          fallbackStartedAt = performance.now();
        }
        if (
          fallbackLunrCalls >= FALLBACK_LUNR_BUDGET ||
          performance.now() - fallbackStartedAt >= FALLBACK_TIME_BUDGET_MS
        ) {
          break;
        }
      }

      for (const { docMap, index, type } of wrappedIndexes) {
        if (isPrimary) {
          if (primaryLunrCalls >= PRIMARY_LUNR_BUDGET) {
            break;
          }
          primaryLunrCalls += 1;
        } else {
          if (
            fallbackLunrCalls >= FALLBACK_LUNR_BUDGET ||
            performance.now() - fallbackStartedAt >= FALLBACK_TIME_BUDGET_MS
          ) {
            break search;
          }
          fallbackLunrCalls += 1;
        }

        const matches = index.query((query) => {
          for (const item of term) {
            query.term(item.value, {
              wildcard: item.wildcard,
              presence: item.presence,
              ...(item.editDistance ? { editDistance: item.editDistance } : null),
            });
          }
        });

        for (const result of matches.slice(0, limit)) {
          if (seenRefs.has(result.ref)) {
            continue;
          }
          const rawDocument = docMap.get(result.ref);
          if (!rawDocument) {
            continue;
          }
          seenRefs.add(result.ref);

          let document = rawDocument;
          let metadata = result.matchData.metadata;
          if (type === SearchDocumentType.Content) {
            const windowed = windowContentMatch(rawDocument, metadata, CONTENT_WINDOW_CHARS);
            document = windowed.document;
            metadata = windowed.metadata;
          }

          results.push({
            document,
            type,
            page: type !== SearchDocumentType.Title ? titleMap.get(rawDocument.p) : undefined,
            metadata,
            tokens,
            score: result.score,
          });

          if (results.length >= limit) {
            break search;
          }
        }
      }
    }

    sortSearchResults(results);
    processTreeStatusOfSearchResults(results);
    queryCache.set(cacheKey, results);
    return results;
  }
}

async function legacyFetchIndexes(baseUrl, searchContext) {
  const url = `${baseUrl}${searchIndexUrl.replace(
    "{dir}",
    searchContext ? `-${searchContext.replace(/\//g, "-")}` : "",
  )}`;
  // Catch potential attacks.
  const fullUrl = new URL(url, location.origin);
  if (fullUrl.origin !== location.origin) {
    throw new Error("Unexpected version url");
  }
  const json = await (await fetch(url)).json();
  const wrappedIndexes = json.map(({ documents, index }, type) => {
    const docMap = new Map();
    for (const doc of documents) {
      docMap.set(doc.i.toString(), doc);
    }
    return {
      type,
      documents,
      docMap,
      index: lunr.Index.load(index),
    };
  });

  const titleMap = new Map();
  if (wrappedIndexes[0]) {
    for (const doc of wrappedIndexes[0].documents) {
      titleMap.set(doc.i, doc);
    }
  }

  const zhDictionary = Array.from(
    json.reduce((acc, item) => {
      for (const tuple of item.index.invertedIndex) {
        if (tuple[0] && /\p{Unified_Ideograph}/u.test(tuple[0][0])) {
          acc.add(tuple[0]);
        }
      }
      return acc;
    }, new Set()),
  );

  return {
    wrappedIndexes,
    titleMap,
    dictIndex: buildZhDictIndex(zhDictionary),
    queryCache: new LruCache(QUERY_CACHE_SIZE),
    stopWordPipelines: buildStopWordPipelines(),
  };
}

Comlink.expose(SearchWorker);
