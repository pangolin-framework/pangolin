const fs = require('node:fs');
const path = require('node:path');

const LOCALE_COPY = {
  'zh-Hant': {
    summary:
      'panGOlin Framework 是為中大型 Go 應用程式設計的模組化單體框架，強調編譯期模組 DAG、明確建構子 DI、嚴格工作單元（UOW）、預設拒絕的多租戶／資源 Scope 隔離、Entity-First 三資料庫可攜性（PostgreSQL / MySQL / SQLite），以及 Outbox / Inbox 可靠事件。',
    invariantsTitle: '核心架構不變條件（AI 開發必讀 — 寫程式前請先停下來讀完第 0 條）',
    invariants: [
      '【第 0 條：禁止把 panGOlin 當一般 Go 工具庫只切資料夾】每個業務領域都必須在 `modules/<name>/` 實作 panGOlin Module 契約（`ModuleMetadata() module.Metadata`、`DependsOn() []module.Ref`、`Configure(b module.RootBuilder) error`），並透過 `module.Of[m_<name>.Module]()` 註冊進 `modules/registry.go`（建議先跑 `pangolin module add <name> --preset service`）；`internal/` 的 `books` 僅為根應用示範，絕不可照抄 `internal/` 切資料夾或在 `main.go` 手動 `NewRepo`/`NewService` 硬串。`Export(...)` 只暴露公開 Service／Port／`contracts`，絕不 Export 私有 `*Repository`/`*Store`，亦不可跨模組 import 他模組私有子套件（由 `archguard_test.go` 的 `EnforceModuleContracts` 自動把關，禁止刪除或跳過測試）。',
      '模組與 DI：所有模組於編譯期明確註冊，不提供動態熱插拔；依賴僅透過建構子與公開 Port 注入，未 Export 的服務對其他模組不可見。',
      '分層邊界：Domain 只依賴標準庫與薄基元；Application 不 import 具體 DB／Broker／HTTP Adapter；跨模組禁止直接存取他模組私有資料表，只走公開 Port 或事件。',
      '工作單元（UOW）：業務讀寫一律透過 `UnitOfWorkManager.Within`（或 `application.CommandResult` / `QueryResult`），不可退回 Pool 自動提交或跨 goroutine 共用單一 Executor。',
      '多租戶與權限：Tenant／Scope 憑證由認證與 Resolver 安裝於不可變 `context.Context`，絕不信任請求 DTO 自報 owner；Permission 採預設拒絕且明確 Deny 優先。',
      '跨資料庫可攜性：業務與 Seed 保持 Entity-First 與方言中立（透過 `persistence/database`、`persistence/datafilter`、`persistence/seed`），僅靠啟動設定即可切換 PostgreSQL／MySQL／SQLite。',
      '統一可 DI 時鐘（`kernel/clock`）：業務與框架程式碼一律透過建構子注入 `clock.Clock`／`clock.TimerClock`（Runtime 自動提供 Host 內建 Singleton，免寫 `DependsOn`），禁止直接呼叫 `time.Now`/`time.Sleep`/SQL `NOW()`，測試一律使用 `*clock.Fake`（推薦 `clock.NewSentinelFake()`），由 `tools/archguard` 五條時鐘規則自動把關。',
    ],
    aiIndexTitle: 'AI 索引與多語系入口',
    fullManualLabel: '完整單檔手冊（含展開之 Go 範例程式碼）',
    fullManualDesc: '將所有文件依閱讀順序合併並展開 `_snippets/*.go` 的完整純文字版本，適合長 Context AI 一次讀取。',
    overviewHeading: '導覽與核心總覽',
    localeNames: {
      'zh-Hant': '繁體中文',
      en: 'English',
      'ja-JP': '日本語',
    },
    localeLinkDesc: name => `panGOlin Framework ${name} 版 llms.txt 索引`,
  },
  en: {
    summary:
      'panGOlin Framework is a modular monolith application framework for medium-to-large Go systems featuring compile-time module DAGs, explicit constructor DI, strict Unit of Work (UOW) transactions, fail-closed multi-tenancy and resource scopes, Entity-First three-database portability (PostgreSQL / MySQL / SQLite), and reliable Outbox / Inbox events.',
    invariantsTitle: 'Core Architectural Invariants (STOP — Read Rule 0 Before Generating Code)',
    invariants: [
      '[RULE 0 — DO NOT TREAT panGOlin AS PLAIN GO UTILITY PACKAGES] Never add a business domain by just splitting folders under `internal/` or wiring `NewRepo`/`NewService` manually in `main.go`. Every business domain MUST live under `modules/<name>/` and implement the panGOlin Module Contract (`ModuleMetadata() module.Metadata`, `DependsOn() []module.Ref`, `Configure(b module.RootBuilder) error`), registered via `module.Of[m_<name>.Module]()` in `modules/registry.go` (prefer `pangolin module add <name> --preset service`). `Export(...)` ONLY public Application Services/Ports/`contracts` — NEVER export private `*Repository`/`*Store` and NEVER import another module\'s private subpackages (enforced automatically by `archguard_test.go` `EnforceModuleContracts`; never delete or skip it).',
      'Modules & DI: Modules are registered explicitly at compile time with no runtime hot-swapping; inject dependencies via constructors and exported Ports only.',
      'Layer Boundaries: Domain depends only on stdlib and thin primitives; Application must not import concrete DB, Broker, or HTTP adapters; never query another module\'s private tables directly.',
      'Unit of Work (UOW): All business reads and writes run inside `UnitOfWorkManager.Within` (or `application.CommandResult` / `QueryResult`); never fall back to pool autocommit or share one Executor across goroutines.',
      'Multi-Tenancy & Authz: Tenant/Scope bindings are installed into immutable `context.Context` only after authentication and resolution; never trust owner IDs from request DTOs; permissions are default-deny with explicit user deny precedence.',
      'Database Portability: Keep repositories and seeding Entity-First and dialect-neutral via `persistence/database`, `persistence/datafilter`, and `persistence/seed` so deployments switch PostgreSQL / MySQL / SQLite by configuration alone.',
      'Unified DI Clock (`kernel/clock`): Always inject `clock.Clock` / `clock.TimerClock` via constructors (auto-provided as host built-in Singletons by Runtime with zero `DependsOn` boilerplate); never call `time.Now`, `time.Sleep`, or SQL `NOW()` directly, and write deterministic tests with `*clock.Fake` (`clock.NewSentinelFake()`), enforced by `tools/archguard`.',
    ],
    aiIndexTitle: 'AI Index & Multi-Locale Entrypoints',
    fullManualLabel: 'Complete Single-File Manual (with Expanded Go Snippets)',
    fullManualDesc: 'All documentation pages concatenated in reading order with inline Go code snippets for long-context LLMs.',
    overviewHeading: 'Overview & Core Guides',
    localeNames: {
      'zh-Hant': 'Traditional Chinese (繁體中文)',
      en: 'English',
      'ja-JP': 'Japanese (日本語)',
    },
    localeLinkDesc: name => `panGOlin Framework ${name} llms.txt index`,
  },
  'ja-JP': {
    summary:
      'panGOlin Framework は中〜大規模 Go アプリケーション向けのモジュラーモノリスフレームワークです。コンパイル時モジュール DAG、明示的コンストラクタ DI、厳格な Unit of Work（UOW）、Fail-closed なマルチテナント／リソース Scope 分離、Entity-First の 3 DB 可搬性（PostgreSQL / MySQL / SQLite）、および Outbox / Inbox 信頼配信を提供します。',
    invariantsTitle: 'コアアーキテクチャ不変条件（AI 開発必読 — コード生成前に第 0 条を必ず確認）',
    invariants: [
      '【第 0 条：panGOlin を単なる Go ユーティリティ集としてフォルダ分割しない】新規業務ドメインを `internal/` へのフォルダ分割や `main.go` での手動 `NewRepo`/`NewService` 組み立てで追加してはなりません。すべての業務ドメインは `modules/<name>/` 配下に配置し、panGOlin Module 契約（`ModuleMetadata() module.Metadata`・`DependsOn() []module.Ref`・`Configure(b module.RootBuilder) error`）を実装して `modules/registry.go` へ `module.Of[m_<name>.Module]()` で登録します（`pangolin module add <name> --preset service` を推奨）。`Export(...)` は公開 Service／Port／`contracts` のみに限定し、内部 `*Repository`/`*Store` の Export や他モジュール内部パッケージの直接 import は禁止です（`archguard_test.go` の `EnforceModuleContracts` が自動検査します）。',
      'モジュールと DI：すべてのモジュールはコンパイル時に明示登録し、動的ホットスワップは非対応。依存はコンストラクタと公開 Port 経由でのみ注入します。',
      'レイヤ境界：Domain は標準ライブラリと薄いプリミティブのみに依存し、Application は具体的な DB／Broker／HTTP アダプタを import しません。他モジュールのプライベートテーブルへの直接アクセスは禁止です。',
      'Unit of Work（UOW）：業務の読み書きは必ず `UnitOfWorkManager.Within`（または `application.CommandResult` / `QueryResult`）内で行い、Pool 自動コミットへのフォールバックや単一 Executor の並列共有は禁止です。',
      'マルチテナントと認可：Tenant／Scope バインディングは認証・解決後に不変な `context.Context` へ設定され、DTO の自己申告 owner は信用しません。権限はデフォルト拒否・明示的 Deny 優先です。',
      'DB 可搬性：`persistence/database`・`persistence/datafilter`・`persistence/seed` による Entity-First／方言中立設計を維持し、設定変更のみで PostgreSQL／MySQL／SQLite を切り替えられます。',
      '統一 DI クロック（`kernel/clock`）：業務・フレームワークコードでは必ずコンストラクタから `clock.Clock`／`clock.TimerClock` を注入します（Runtime がホスト組み込み Singleton を自動登録するため `DependsOn` 不要）。`time.Now`・`time.Sleep`・SQL `NOW()` の直書きを禁止し、テストは `*clock.Fake`（`clock.NewSentinelFake()` 推奨）で決定論的に検証します（`tools/archguard` で自動強制）。',
    ],
    aiIndexTitle: 'AI インデックスと多言語エントリポイント',
    fullManualLabel: '完全版シングルファイルマニュアル（Go サンプル展開済み）',
    fullManualDesc: '全ドキュメントを推奨学習順に結合し `_snippets/*.go` を展開した長文コンテキスト AI 向けテキストです。',
    overviewHeading: '概要とコアガイド',
    localeNames: {
      'zh-Hant': '繁体字中国語 (繁體中文)',
      en: '英語 (English)',
      'ja-JP': '日本語',
    },
    localeLinkDesc: name => `panGOlin Framework ${name} 版 llms.txt インデックス`,
  },
};

function normalizeNewlines(text) {
  return text.replace(/\r\n/g, '\n');
}

function unquoteYaml(value) {
  const trimmed = value.trim();
  if ((trimmed.startsWith('"') && trimmed.endsWith('"')) || (trimmed.startsWith("'") && trimmed.endsWith("'"))) {
    return trimmed.slice(1, -1);
  }
  return trimmed;
}

function parseFrontmatter(raw) {
  const normalized = normalizeNewlines(raw);
  const match = normalized.match(/^---\n([\s\S]*?)\n---\n?/);
  if (!match) return {meta: {}, body: normalized};
  const meta = {};
  for (const line of match[1].split('\n')) {
    const kv = line.match(/^([A-Za-z0-9_-]+):\s*(.*)$/);
    if (kv) meta[kv[1]] = unquoteYaml(kv[2]);
  }
  return {meta, body: normalized.slice(match[0].length)};
}

function parseJsxAttributes(attrString) {
  const attrs = {};
  for (const match of attrString.matchAll(/([A-Za-z0-9_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')/g)) {
    attrs[match[1]] = match[2] ?? match[3] ?? '';
  }
  return attrs;
}

function transformMdxToMarkdown(body, docFilePath) {
  const docDir = path.dirname(docFilePath);
  const snippetImports = new Map();
  const lines = normalizeNewlines(body).split('\n');
  const out = [];
  let inFence = false;
  let fenceMarker = '';

  for (const line of lines) {
    const fenceMatch = line.match(/^\s*(```+|~~~+)/);
    if (fenceMatch) {
      const marker = fenceMatch[1][0];
      if (!inFence) {
        inFence = true;
        fenceMarker = marker;
      } else if (marker === fenceMarker) {
        inFence = false;
        fenceMarker = '';
      }
      out.push(line);
      continue;
    }

    if (inFence) {
      out.push(line);
      continue;
    }

    const importMatch = line.match(/^\s*import\s+([A-Za-z_$][A-Za-z0-9_$]*)\s+from\s+['"]([^'"]+)['"];?\s*$/);
    if (importMatch) {
      const [, ident, importPath] = importMatch;
      if (!importPath.startsWith('@theme/') && /\.(?:go|sql|json|ya?ml|txt|sh|ps1|toml)$/.test(importPath)) {
        const resolved = path.resolve(docDir, importPath);
        if (!fs.existsSync(resolved)) {
          throw new Error(`Missing MDX snippet referenced by ${docFilePath}: ${importPath}`);
        }
        snippetImports.set(ident, normalizeNewlines(fs.readFileSync(resolved, 'utf8')).trimEnd());
      }
      continue;
    }

    const codeBlockMatch = line.match(/^\s*<CodeBlock\b([^>]*)>\{([A-Za-z_$][A-Za-z0-9_$]*)\}<\/CodeBlock>\s*$/);
    if (codeBlockMatch) {
      const attrs = parseJsxAttributes(codeBlockMatch[1]);
      const ident = codeBlockMatch[2];
      if (!snippetImports.has(ident)) {
        throw new Error(`Unknown CodeBlock snippet identifier '${ident}' in ${docFilePath}`);
      }
      const lang = attrs.language || '';
      const info = attrs.title ? `${lang} title="${attrs.title}"`.trim() : lang;
      out.push(`\`\`\`${info}`);
      out.push(snippetImports.get(ident));
      out.push('```');
      continue;
    }

    if (/^\s*<\/?Tabs\b[^>]*>\s*$/.test(line) || /^\s*<\/TabItem>\s*$/.test(line)) {
      continue;
    }

    const tabItemMatch = line.match(/^\s*<TabItem\b([^>]*)>\s*$/);
    if (tabItemMatch) {
      const attrs = parseJsxAttributes(tabItemMatch[1]);
      const label = attrs.label || attrs.value;
      if (label) {
        out.push(`**${label}**`);
      }
      continue;
    }

    out.push(line);
  }

  // Collapse runs of 3+ empty lines outside fenced blocks to at most 2.
  const collapsed = [];
  let blankCount = 0;
  let fenceState = false;
  let activeMarker = '';
  for (const line of out) {
    const fm = line.match(/^\s*(```+|~~~+)/);
    if (fm) {
      const marker = fm[1][0];
      if (!fenceState) {
        fenceState = true;
        activeMarker = marker;
      } else if (marker === activeMarker) {
        fenceState = false;
        activeMarker = '';
      }
      blankCount = 0;
      collapsed.push(line);
      continue;
    }
    if (!fenceState && line.trim() === '') {
      blankCount++;
      if (blankCount > 2) continue;
    } else {
      blankCount = 0;
    }
    collapsed.push(line);
  }

  return collapsed.join('\n').trim();
}

function rewriteMarkdownLinks(markdown, {docId, activeRouteVersion, origin, cleanBase, docsRoot}) {
  const docDir = path.posix.dirname(docId);
  const lines = normalizeNewlines(markdown).split('\n');
  const out = [];
  let inFence = false;
  let fenceMarker = '';

  for (const line of lines) {
    const fm = line.match(/^\s*(```+|~~~+)/);
    if (fm) {
      const marker = fm[1][0];
      if (!inFence) {
        inFence = true;
        fenceMarker = marker;
      } else if (marker === fenceMarker) {
        inFence = false;
        fenceMarker = '';
      }
      out.push(line);
      continue;
    }
    if (inFence) {
      out.push(line);
      continue;
    }

    out.push(
      line.replace(/(!?\[[^\]]*\])\(([^)\s]+)\)/g, (full, prefix, rawTarget) => {
        if (prefix.startsWith('!')) return full;
        if (/^(?:https?:|mailto:|tel:|#|\/)/i.test(rawTarget)) return full;
        const hashIdx = rawTarget.indexOf('#');
        const relPart = hashIdx >= 0 ? rawTarget.slice(0, hashIdx) : rawTarget;
        const hash = hashIdx >= 0 ? rawTarget.slice(hashIdx) : '';
        if (!/\.mdx?$/i.test(relPart)) return full;
        const joined = path.posix.normalize(docDir === '.' ? relPart : path.posix.join(docDir, relPart));
        if (joined.startsWith('..')) return full;
        const targetId = joined.replace(/\.mdx?$/i, '');
        resolveDocFile(docsRoot, targetId);
        return `${prefix}(${origin}${cleanBase}docs/${activeRouteVersion}/${targetId}.md${hash})`;
      }),
    );
  }
  return out.join('\n');
}

function loadCategoryTranslations(siteDir, locale, defaultLocale, versionKey) {
  if (locale === defaultLocale) return {};
  const fileName = versionKey === 'current' ? 'current.json' : `version-${versionKey}.json`;
  const jsonPath = path.join(siteDir, 'i18n', locale, 'docusaurus-plugin-content-docs', fileName);
  if (!fs.existsSync(jsonPath)) return {};
  return JSON.parse(fs.readFileSync(jsonPath, 'utf8'));
}

function loadSidebarItems(siteDir, versionKey) {
  if (versionKey === 'current') {
    const sidebarPath = path.join(siteDir, 'sidebars.js');
    delete require.cache[require.resolve(sidebarPath)];
    return require(sidebarPath).manual;
  }
  const versionedSidebarPath = path.join(siteDir, 'versioned_sidebars', `version-${versionKey}-sidebars.json`);
  return JSON.parse(fs.readFileSync(versionedSidebarPath, 'utf8')).manual;
}

function resolveDocsRoot(siteDir, locale, defaultLocale, versionKey) {
  if (locale === defaultLocale) {
    return versionKey === 'current'
      ? path.join(siteDir, 'content')
      : path.join(siteDir, 'versioned_docs', `version-${versionKey}`);
  }
  const folder = versionKey === 'current' ? 'current' : `version-${versionKey}`;
  return path.join(siteDir, 'i18n', locale, 'docusaurus-plugin-content-docs', folder);
}

function resolveDocFile(docsRoot, docId) {
  for (const ext of ['.md', '.mdx']) {
    const candidate = path.join(docsRoot, `${docId}${ext}`);
    if (fs.existsSync(candidate)) return candidate;
  }
  throw new Error(`Missing doc source for id '${docId}' under ${docsRoot}`);
}

function collectNestedDocIds(items) {
  const ids = [];
  for (const item of items) {
    if (typeof item === 'string') {
      ids.push(item);
    } else if (item && item.type === 'doc' && item.id) {
      ids.push(item.id);
    } else if (item && item.type === 'category') {
      if (item.link && item.link.type === 'doc' && item.link.id) {
        ids.push(item.link.id);
      }
      ids.push(...collectNestedDocIds(item.items || []));
    }
  }
  return ids;
}

function collectSidebarSections(sidebarItems, translations, overviewHeading) {
  const sections = [];
  let overviewSection = null;
  const seen = new Set();

  function addUnique(target, ids) {
    for (const id of ids) {
      if (seen.has(id)) continue;
      seen.add(id);
      target.docs.push(id);
    }
  }

  for (const item of sidebarItems) {
    if (typeof item === 'string' || (item && item.type === 'doc')) {
      const id = typeof item === 'string' ? item : item.id;
      if (!overviewSection) {
        overviewSection = {heading: overviewHeading, docs: []};
        sections.push(overviewSection);
      }
      addUnique(overviewSection, [id]);
    } else if (item && item.type === 'category') {
      const key = `sidebar.manual.category.${item.label}`;
      const heading = translations[key]?.message || item.label;
      const section = {heading, docs: []};
      const ids = [];
      if (item.link && item.link.type === 'doc' && item.link.id) {
        ids.push(item.link.id);
      }
      ids.push(...collectNestedDocIds(item.items || []));
      addUnique(section, ids);
      if (section.docs.length > 0) sections.push(section);
    }
  }
  return sections;
}

function localeBasePath(rootBaseUrl, locale, defaultLocale) {
  const cleanRoot = rootBaseUrl.endsWith('/') ? rootBaseUrl : `${rootBaseUrl}/`;
  return locale === defaultLocale ? cleanRoot : `${cleanRoot}${locale}/`;
}

function generateLlmsArtifacts({
  siteDir,
  outDir,
  locale,
  defaultLocale = 'zh-Hant',
  locales = ['zh-Hant', 'en', 'ja-JP'],
  siteUrl,
  baseUrl,
  rootBaseUrl,
  version,
}) {
  const copy = LOCALE_COPY[locale] || LOCALE_COPY.en;
  const versionKey = version.lastVersion;
  const activeRouteVersion = versionKey === 'current' ? version.currentPath : versionKey;
  const displayVersion = `v${versionKey === 'current' ? version.productVersion : versionKey}`;
  const origin = siteUrl.replace(/\/$/, '');
  const cleanBase = baseUrl.endsWith('/') ? baseUrl : `${baseUrl}/`;
  const cleanRoot = (rootBaseUrl || '/').endsWith('/') ? (rootBaseUrl || '/') : `${rootBaseUrl}/`;

  const docsRoot = resolveDocsRoot(siteDir, locale, defaultLocale, versionKey);
  const sidebarItems = loadSidebarItems(siteDir, versionKey);
  const translations = loadCategoryTranslations(siteDir, locale, defaultLocale, versionKey);
  const sections = collectSidebarSections(sidebarItems, translations, copy.overviewHeading);

  const llmsLines = [
    `# panGOlin Framework (${displayVersion})`,
    '',
    `> ${copy.summary}`,
    '',
    `## ${copy.invariantsTitle}`,
    '',
    ...copy.invariants.map(item => `- ${item}`),
    '',
    `## ${copy.aiIndexTitle}`,
    '',
    `- [${copy.fullManualLabel}](${origin}${cleanBase}llms-full.txt): ${copy.fullManualDesc}`,
  ];

  for (const loc of locales) {
    if (loc === locale) continue;
    const locName = copy.localeNames[loc] || loc;
    const locPath = localeBasePath(cleanRoot, loc, defaultLocale);
    llmsLines.push(`- [${locName} llms.txt](${origin}${locPath}llms.txt): ${copy.localeLinkDesc(locName)}`);
  }
  llmsLines.push('');

  const fullParts = [
    `# panGOlin Framework (${displayVersion}) — Full Documentation`,
    '',
    `> ${copy.summary}`,
    '',
    `Index: ${origin}${cleanBase}llms.txt`,
    '',
    `## ${copy.invariantsTitle}`,
    '',
    ...copy.invariants.map(item => `- ${item}`),
  ];

  let docCount = 0;
  for (const section of sections) {
    llmsLines.push(`## ${section.heading}`, '');
    for (const docId of section.docs) {
      const filePath = resolveDocFile(docsRoot, docId);
      const raw = fs.readFileSync(filePath, 'utf8');
      const {meta, body} = parseFrontmatter(raw);
      const title = meta.title || docId;
      const description = meta.description || '';
      const cleanBody = rewriteMarkdownLinks(transformMdxToMarkdown(body, filePath), {
        docId,
        activeRouteVersion,
        origin,
        cleanBase,
        docsRoot,
      });

      const mdRelPath = `docs/${activeRouteVersion}/${docId}.md`;
      const mdOutPath = path.join(outDir, ...mdRelPath.split('/'));
      const mdUrl = `${origin}${cleanBase}${mdRelPath}`;
      const htmlRoute =
        meta.slug === '/'
          ? `docs/${activeRouteVersion}/`
          : `docs/${activeRouteVersion}/${docId.replace(/\/index$/, '')}/`;
      const htmlUrl = `${origin}${cleanBase}${htmlRoute}`;

      fs.mkdirSync(path.dirname(mdOutPath), {recursive: true});
      const pageMarkdown = [
        `# ${title}`,
        '',
        `> Source: ${htmlUrl}`,
        ...(description ? [`> Summary: ${description}`] : []),
        '',
        cleanBody,
        '',
      ].join('\n');
      fs.writeFileSync(mdOutPath, pageMarkdown, 'utf8');

      llmsLines.push(description ? `- [${title}](${mdUrl}): ${description}` : `- [${title}](${mdUrl})`);

      fullParts.push(
        '',
        '---',
        '',
        `# ${title}`,
        '',
        `Source: ${htmlUrl}`,
        `Markdown: ${mdUrl}`,
        '',
        cleanBody,
      );
      docCount++;
    }
    llmsLines.push('');
  }

  const llmsPath = path.join(outDir, 'llms.txt');
  const llmsFullPath = path.join(outDir, 'llms-full.txt');
  fs.writeFileSync(llmsPath, llmsLines.join('\n').trimEnd() + '\n', 'utf8');
  fs.writeFileSync(llmsFullPath, fullParts.join('\n').trimEnd() + '\n', 'utf8');

  return {docCount, llmsPath, llmsFullPath, activeRouteVersion};
}

module.exports = {
  parseFrontmatter,
  transformMdxToMarkdown,
  rewriteMarkdownLinks,
  collectSidebarSections,
  generateLlmsArtifacts,
};
