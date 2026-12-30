const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const test = require('node:test');

const source = fs.readFileSync(path.join(__dirname, '../web/app.js'), 'utf8');
// Run the actual application helpers, without the initial page load.
const script = source.replace(/\brender\(\);\s*$/, '');
function fixture(fetch, hash = '#dogs') {
  const elements = new Map([
    ['#dog-results', {innerHTML: ''}],
    ['#dog-search', {value: ''}],
    ['#notice', {}],
    ['#view', {innerHTML: ''}],
    ['#breadcrumb', {}],
    ['#review-count', {}],
  ]);
  const context = vm.createContext({
    fetch, URLSearchParams, URL, location: {search: '', hash},
    setTimeout: () => 0, clearTimeout: () => {},
    document: {
      querySelector: key => elements.get(key),
      querySelectorAll: () => [],
      addEventListener: () => {},
    },
    window: {addEventListener: () => {}, setInterval: () => {}},
  });
  vm.runInContext(script, context);
  return {elements, run: expr => vm.runInContext(expr, context)};
}
const response = data => ({ok: true, json: async () => data});
const page = (n, size, total, items = []) => ({
  page: n, page_size: size, total, total_pages: Math.max(1, Math.ceil(total / size)), items,
});

test('pagination shows the last partial page and disables only forward controls', () => {
  const {run} = fixture(() => { throw Error('unexpected network request'); });
  const html = run("pagination({page:8,page_size:50,total:357,total_pages:8},'dogs')");
  assert.match(html, /Showing 351–357 of 357/);
  assert.match(html, /data-page="9" disabled>Next/);
  assert.match(html, /data-page="7">Previous/);
  assert.match(html, /value="50" selected/);
  assert.match(html, /data-page-jump="dogs"/);
});

test('dog searches reset the page and earlier requests cannot overwrite newer results', async () => {
  const requests = [];
  const {run, elements} = fixture(url => new Promise(resolve => requests.push({url, resolve})));
  const old = run("dogList.page=8; loadDogs()");
  elements.get('#dog-search').value = 'Boxer & Co';
  const recent = run("searchDogs()");
  assert.match(requests[0].url, /page=8/);
  const params = new URL(requests[1].url, 'https://example.invalid').searchParams;
  assert.equal(params.get('page'), '1');
  assert.equal(params.get('q'), 'Boxer & Co');
  requests[1].resolve(response(page(1, 50, 1, [{id: 3, name: 'Latest dog'}])));
  await recent;
  requests[0].resolve(response(page(8, 50, 357, [{id: 4, name: 'Stale dog'}])));
  await old;
  assert.match(elements.get('#dog-results').innerHTML, /Latest dog/);
  assert.doesNotMatch(elements.get('#dog-results').innerHTML, /Stale dog/);
});

test('queue refresh retains page and adopts the server-clamped page', async () => {
  const requested = [];
  let queueResponse = page(7, 50, 357);
  const {run, elements} = fixture(async url => {
    if (url === '/api/status') return response({queued: 357, running: 0, failed: 0, conflicts: 0});
    requested.push(url);
    return response(queueResponse);
  }, '#jobs');
  await run("setListPage('jobs',7)");
  await run("render()");
  assert.ok(requested.every(url => url.includes('page=7&page_size=50')));
  queueResponse = page(1, 50, 0);
  await run("render()");
  assert.equal(run("queueList.page"), 1);
  assert.match(elements.get('#view').innerHTML, /0 results/);
  await run("render()");
  assert.match(requested.at(-1), /page=1&page_size=50/);
});
