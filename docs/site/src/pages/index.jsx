import React from 'react';
import Layout from '@theme/Layout';
import Link from '@docusaurus/Link';
import Translate, {translate} from '@docusaurus/Translate';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import CodeBlock from '@theme/CodeBlock';

export default function Home() {
  const {siteConfig} = useDocusaurusContext();
  const {docsPath, currentLabel, lastVersion} = siteConfig.customFields;
  const versionLabel = lastVersion === 'current' ? currentLabel : `v${lastVersion}`;
  const llmsPath = `pathname://${siteConfig.baseUrl}llms.txt`;
  const topics = [
    {
      label: translate({id: 'home.topic.modules.label', message: '組裝應用'}),
      title: translate({id: 'home.topic.modules.title', message: '依賴與生命週期，由你明確定義。'}),
      text: translate({id: 'home.topic.modules.text', message: '透過 Module、DI 與 Runtime，讓每個資源的建立、使用與清理都有擁有者。'}),
      path: 'fundamentals/modules',
      icon: '◈',
    },
    {
      label: translate({id: 'home.topic.uow.label', message: '維護邊界'}),
      title: translate({id: 'home.topic.uow.title', message: '在同一個工作單元內完成業務。'}),
      text: translate({id: 'home.topic.uow.text', message: 'Required 交易、可信 Tenant Scope 與中立資料存取，從入口一路維護資料邊界。'}),
      path: 'data/unit-of-work',
      icon: '▣',
    },
    {
      label: translate({id: 'home.topic.events.label', message: '傳遞變更'}),
      title: translate({id: 'home.topic.events.title', message: '事件先保存，再跨程序配送。'}),
      text: translate({id: 'home.topic.events.text', message: '沿著 Bookstore 的 Outbox、JetStream 與 Inbox，理解重送與處理去重的責任。'}),
      path: 'events/integration-events',
      icon: '⇌',
    },
    {
      label: translate({id: 'home.topic.guardrails.label', message: '工程護欄與 AI 防禦'}),
      title: translate({id: 'home.topic.guardrails.title', message: '靜態裁判與 AI 脈絡，把邊界違規擋在提交前。'}),
      text: translate({id: 'home.topic.guardrails.text', message: '以 tools/archguard、外部裁判 pangolin check（含反竄改與零逃生配額）、內建四份 AI 規則檔與 llms.txt，在「寫→測→修」閉環中守住架構與資料邊界。'}),
      path: 'reference/archguard-and-anti-patterns',
      icon: '❖',
      extraLinks: [
        {
          to: `${docsPath}getting-started/capability-catalog/`,
          label: translate({id: 'home.topic.guardrails.catalogLink', message: '套件選型導覽'}),
        },
        {
          to: llmsPath,
          label: translate({id: 'home.topic.guardrails.llmsLink', message: 'llms.txt'}),
        },
      ],
    },
  ];
  return (
    <Layout
      title={translate({id: 'home.meta.title', message: '官方文件'})}
      description={translate({id: 'home.meta.description', message: 'panGOlin Framework 官方文件：以顯式模組、嚴格工作單元交易、PostgreSQL RLS、Outbox/Inbox 與 archguard 靜態護欄打造可長期演進的 Go 單體應用。'})}
    >
      <main>
        <section className="pg-hero">
          <div className="container pg-hero-grid">
            <div>
              <div className="pg-eyebrow">GO MODULAR APPLICATION FRAMEWORK</div>
              <h1>
                <Translate id="home.hero.line1">顯式模組、嚴格交易、可靠事件，</Translate><br/>
                <Translate id="home.hero.line2">經得起高速演進的</Translate><br/>
                <em><Translate id="home.hero.line3">Go 單體基座。</Translate></em>
              </h1>
              <p className="pg-lead">
                <Translate id="home.hero.lead">保留 Go 的顯式簡潔、拒絕隱式魔術。透過 DI 可見性、工作單元、PostgreSQL RLS、Outbox/Inbox 與 archguard 靜態護欄，讓工程師與 AI 代理在架構與資料邊界上不走偏。</Translate>
              </p>
              <div className="pg-actions">
                <Link className="button button--primary button--lg" to={`${docsPath}getting-started/installation/`}>
                  <Translate id="home.hero.cta.start">開始使用</Translate>
                </Link>
                <Link className="button button--outline button--primary button--lg" to={`${docsPath}samples/`}>
                  <Translate id="home.hero.cta.samples">查看使用範例</Translate>
                </Link>
              </div>
              <p className="pg-version">
                <span className="pg-pill">{versionLabel}</span>{' '}
                <Translate id="home.hero.versionNote">從完整程式開始，依需求加入功能</Translate>
              </p>
            </div>
            <div className="pg-flow" aria-label={translate({id: 'home.flow.aria', message: '第一個 panGOlin 應用：執行程式、組裝服務並輸出問候訊息'})}>
              <div className="pg-flow-top"><span className="pg-flow-dot"/> HELLO-PANGOLIN <span className="pg-flow-tag">GO</span></div>
              <div className="pg-flow-request"><span>YOUR APPLICATION</span><code>go run .</code><small><Translate id="home.flow.noDb">你的 main.go · 不需要資料庫</Translate></small></div>
              <div className="pg-flow-transaction">
                <div className="pg-flow-caption">PANGOLIN FRAMEWORK</div>
                <div className="pg-flow-stores">
                  <span>Module<small><Translate id="home.flow.module">組織功能</Translate></small></span>
                  <span className="pg-flow-plus">＋</span>
                  <span>Service<small><Translate id="home.flow.service">注入依賴</Translate></small></span>
                </div>
                <div className="pg-flow-commit">Hello, panGOlin!</div>
              </div>
              <div className="pg-flow-line"/>
              <div className="pg-flow-events">
                <span><Translate id="home.flow.step1">讀取設定</Translate></span>
                <span><Translate id="home.flow.step2">啟動應用</Translate></span>
                <span><Translate id="home.flow.step3">釋放資源</Translate></span>
              </div>
              <div className="pg-flow-bottom"><Translate id="home.flow.bottom">完整程式與預期輸出，照著做就能跑</Translate></div>
            </div>
          </div>
        </section>
        <section className="container pg-section">
          <div className="pg-section-heading">
            <div>
              <div className="pg-eyebrow">BUILD YOUR APPLICATION, STEP BY STEP</div>
              <h2><Translate id="home.section.title">把需要的功能，加入你的應用。</Translate></h2>
            </div>
            <Link to={`${docsPath}concepts/architecture/`}><Translate id="home.section.archLink">安排你的應用程式</Translate></Link>
          </div>
          <div className="pg-topics">
            {topics.map(topic => (
              <article className="pg-topic" key={topic.path}>
                <div className="pg-topic-label"><span aria-hidden="true">{topic.icon}</span>{topic.label}</div>
                <h3>{topic.title}</h3>
                <p>{topic.text}</p>
                <div className="pg-topic-links">
                  <Link to={`${docsPath}${topic.path}/`}><Translate id="home.topic.readGuide">閱讀教學</Translate></Link>
                  {topic.extraLinks?.map(link => (
                    <Link key={link.to} to={link.to}>{link.label}</Link>
                  ))}
                </div>
              </article>
            ))}
          </div>
        </section>
        <section className="container pg-section pg-start">
          <div>
            <div className="pg-eyebrow">YOUR FIRST APPLICATION</div>
            <h2><Translate id="home.start.title">先跑出第一個應用，再依需求擴充。</Translate></h2>
            <p><Translate id="home.start.desc">準備 Go、建立自己的專案，直接執行第一個模組。接著用循序教學加入設定、服務與資料存取。</Translate></p>
            <Link to={`${docsPath}getting-started/quickstart/`}><Translate id="home.start.link">開始建立第一個應用</Translate></Link>
          </div>
          <CodeBlock language="bash" title={translate({id: 'home.start.codeTitle', message: '你的應用專案'})}>{'cd hello-pangolin\ngo mod tidy\ngo run .\n# Hello, panGOlin!'}</CodeBlock>
        </section>
        <section className="container pg-status">
          <div>
            <strong><Translate id="home.status.title">依你的需求選擇功能。</Translate></strong>
            <p><Translate id="home.status.desc">從模組與設定開始，逐步使用交易、登入、多租戶與事件。每個指南都說明前置需求、實際用法與目前版本的限制。</Translate></p>
          </div>
          <Link className="button button--secondary" to={`${docsPath}reference/compatibility/`}><Translate id="home.status.link">查看功能相容性</Translate></Link>
        </section>
      </main>
    </Layout>
  );
}
