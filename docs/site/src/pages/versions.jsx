import React from 'react';
import Layout from '@theme/Layout';
import Link from '@docusaurus/Link';
import Translate, {translate} from '@docusaurus/Translate';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import {useAllDocsData} from '@docusaurus/plugin-content-docs/client';

export default function Versions() {
  const {siteConfig} = useDocusaurusContext();
  const {versions} = useAllDocsData().default;
  const {docsPath, productVersion, released = []} = siteConfig.customFields;
  const isDevCurrent = version =>
    version.name === 'current' && (released.includes(productVersion) || productVersion.includes('-'));
  return (
    <Layout
      title={translate({id: 'versions.meta.title', message: '文件版本'})}
      description={translate({id: 'versions.meta.description', message: '選擇你正在使用的 panGOlin 套件版本，閱讀對應的安裝、教學與使用範例。'})}
    >
      <main className="container pg-version-page">
        <div className="pg-eyebrow">DOCUMENTATION VERSIONS</div>
        <h1><Translate id="versions.heading">選擇你的套件版本。</Translate></h1>
        <p className="pg-lead"><Translate id="versions.lead">使用與應用依賴相符的文件，取得正確的安裝方式、API 用法與範例。</Translate></p>
        <table>
          <thead>
            <tr>
              <th><Translate id="versions.table.docs">套件文件</Translate></th>
              <th><Translate id="versions.table.desc">說明</Translate></th>
              <th><Translate id="versions.table.entry">閱讀入口</Translate></th>
            </tr>
          </thead>
          <tbody>
            {versions.map(version => (
              <tr key={version.name}>
                <td><strong>{version.label}</strong></td>
                <td>
                  {isDevCurrent(version)
                    ? <Translate id="versions.row.next">開發中版本的使用指南</Translate>
                    : <Translate id="versions.row.stable">對應正式套件的使用指南</Translate>}
                </td>
                <td><Link to={version.path}><Translate id="versions.row.read">閱讀文件</Translate></Link></td>
              </tr>
            ))}
          </tbody>
        </table>
        {versions.length === 1 && (
          <p>
            <Translate id="versions.singleNote" values={{version: `v${productVersion}`}}>
              {'目前提供 {version} 正式版文件。未來發布新版本後，你可以在頁首切換並繼續閱讀舊版。'}
            </Translate>
          </p>
        )}
        <h2><Translate id="versions.firstTime.title">第一次使用？</Translate></h2>
        <p>
          <Translate
            id="versions.firstTime.body"
            values={{
              installLink: <Link to={`${docsPath}getting-started/installation/`}><Translate id="versions.link.install">安裝與建立專案</Translate></Link>,
              quickstartLink: <Link to={`${docsPath}getting-started/quickstart/`}><Translate id="versions.link.quickstart">第一個應用</Translate></Link>,
              samplesLink: <Link to={`${docsPath}samples/`}><Translate id="versions.link.samples">套件使用範例</Translate></Link>,
            }}
          >
            {'從 {installLink} 開始，再執行 {quickstartLink}。想找某個功能的寫法，可以直接查看 {samplesLink}。'}
          </Translate>
        </p>
        <h2><Translate id="versions.upgrade.title">更新應用之前</Translate></h2>
        <p>
          <Translate
            id="versions.upgrade.body"
            values={{
              compatLink: <Link to={`${docsPath}reference/compatibility/`}><Translate id="versions.link.compat">功能相容性</Translate></Link>,
              upgradeLink: <Link to={`${docsPath}reference/upgrading/`}><Translate id="versions.link.upgrade">升級指南</Translate></Link>,
            }}
          >
            {'確認 {compatLink}，並參考 {upgradeLink} 在自己的環境測試主要操作。'}
          </Translate>
        </p>
      </main>
    </Layout>
  );
}
