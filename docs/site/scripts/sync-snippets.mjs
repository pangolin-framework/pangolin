import {mkdirSync, copyFileSync} from 'node:fs';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

const site = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const repo = path.resolve(site, '../..');
const snippetDirs = [
  path.join(site, 'content/_snippets'),
  path.join(site, 'i18n/en/docusaurus-plugin-content-docs/current/_snippets'),
  path.join(site, 'i18n/ja-JP/docusaurus-plugin-content-docs/current/_snippets'),
];
for (const snippets of snippetDirs) {
  mkdirSync(snippets, {recursive: true});
  for (const sample of ['hello', 'checkout', 'greeting-app', 'root-greeting', 'configuration', 'dependency-injection', 'root-lifecycle', 'lifecycle', 'event-envelope', 'transactions', 'authorization', 'scoped-policy', 'external-authz', 'outbox-inbox', 'startup-checks', 'commit-unknown', 'paging-dto', 'observability', 'platform-services']) {
    copyFileSync(path.resolve(site, '../../examples/basics', sample, 'main.go'), path.join(snippets, `${sample}.go`));
  }
  const checkout = [
    'application/checkout.go', 'application/ports.go', 'application/query.go',
    'bootstrap/run.go', 'bootstrap/server.go', 'bootstrap/checkout.go', 'bootstrap/module_test.go',
    'transport/http/orders.go', 'infrastructure/query.go', 'bootstrap/http_test.go',
    'domain/order.go', 'domain/quantity.go', 'domain/discount.go', 'domain/repository.go',
    'infrastructure/repository.go', 'infrastructure/receipt.go',
    'internal/demo/fixtures.go', 'internal/demo/run.go',
    'domain/order_test.go', 'main_test.go',
  ];
  for (const file of checkout) {
    copyFileSync(path.join(repo, 'examples/basics/checkout', file),
      path.join(snippets, `checkout-${file.replaceAll('/', '-')}`));
  }
  const moduleapp = [
    ['examples/moduleapp/catalog/contracts/contracts.go', 'moduleapp-contracts.go'],
    ['examples/moduleapp/catalog/module.go', 'moduleapp-catalog.go'],
    ['examples/moduleapp/app/module.go', 'moduleapp-app.go'],
  ];
  for (const [source, target] of moduleapp) {
    copyFileSync(path.resolve(repo, source), path.join(snippets, target));
  }
}
console.log('Synced basics examples and the moduleapp contract example; release snapshots retain their own code assets.');
