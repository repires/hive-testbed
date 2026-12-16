// "Filed by" filter in the Hive activity monitor: narrows rows to items a
// given login opened (`item.author`), with "Me" (the signed-in viewer,
// window._hiveUser) first; `author:<login>` in the search box is the same
// filter as text (`author:@me` = you). The functions are lifted straight out
// of index.html so this runs against the shipped source; predicates the
// filed-by paths never call take inert stubs, and needs-attention reads a
// marker field so the combination checks exercise stageTrackerMatches'
// own &&-composition, not the attention predicate (covered elsewhere).
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');

const html = fs.readFileSync(path.join(__dirname, 'static', 'index.html'), 'utf8');

function pick(re, what) {
  const m = html.match(re);
  assert.ok(m, what + ' not found in index.html');
  return m[0];
}

const src = [
  'const window = { _hiveUser: "" };',
  'function stageTrackerActedMatches() { return true; }',
  'function stageTrackerItemNeedsHuman() { return false; }',
  'function stageTrackerItemOnHold() { return false; }',
  'function stageTrackerLabelFamily() { return ""; }',
  'function stageTrackerNeedsAttention(item) { return item._att === true; }',
  'function stageTrackerWaitSince() { return 0; }',
  pick(/const STAGE_TRACKER_PAGE_SIZES = [^\n]*\n/, 'STAGE_TRACKER_PAGE_SIZES'),
  pick(/const STAGE_TRACKER_DEFAULT_PAGE_SIZE = [^\n]*\n/, 'STAGE_TRACKER_DEFAULT_PAGE_SIZE'),
  pick(/const STAGE_TRACKER_AGE_MS = [^\n]*\n/, 'STAGE_TRACKER_AGE_MS'),
  pick(/const STAGE_TRACKER_SORTS = [^\n]*\n/, 'STAGE_TRACKER_SORTS'),
  pick(/const STAGE_TRACKER_ACTED_FILTERS = [^\n]*\n/, 'STAGE_TRACKER_ACTED_FILTERS'),
  pick(/function stageTrackerDefaultFilter\(\) \{[\s\S]*?\n    \}\n/, 'stageTrackerDefaultFilter'),
  pick(/function stageTrackerNormalizeFilter\(raw\) \{[\s\S]*?\n    \}\n/, 'stageTrackerNormalizeFilter'),
  pick(/function stageTrackerFilterActive\(f\) \{[\s\S]*?\n    \}\n/, 'stageTrackerFilterActive'),
  pick(/function stageTrackerSheetFilterCount\(f\) \{[\s\S]*?\n    \}\n/, 'stageTrackerSheetFilterCount'),
  pick(/function stageTrackerFiledByMatches\(item, slug, ctx\) \{[\s\S]*?\n    \}\n/, 'stageTrackerFiledByMatches'),
  pick(/function stageTrackerMatches\(item, f, ctx\) \{[\s\S]*?\n    \}\n/, 'stageTrackerMatches'),
].join('\n');
const api = new Function(src + '; return { window, normalize: stageTrackerNormalizeFilter, defaults: stageTrackerDefaultFilter, active: stageTrackerFilterActive, sheetCount: stageTrackerSheetFilterCount, filedBy: stageTrackerFiledByMatches, matches: stageTrackerMatches };')();

function filt(over) {
  return api.normalize(Object.assign({}, api.defaults(), over || {}));
}
function row(over) {
  return Object.assign({ repo: 'r', number: 42, kind: 'issue', title: 'Crash on save', author: 'Danathar', stage: 30, modifiers: [] }, over || {});
}
const me = { viewerLogin: 'ClubAnderson' };

test('normalize: filedBy defaults empty, non-strings drop, whitespace trims', () => {
  assert.strictEqual(api.defaults().filedBy, '');
  assert.strictEqual(filt({ filedBy: 42 }).filedBy, '');
  assert.strictEqual(filt({ filedBy: '  Danathar ' }).filedBy, 'Danathar');
  assert.strictEqual(filt({ filedBy: '@me' }).filedBy, '@me');
});

test('filedByMatches: case-insensitive login, empty matches all, @me needs a viewer', () => {
  assert.strictEqual(api.filedBy(row(), '', {}), true);
  assert.strictEqual(api.filedBy(row(), 'danathar', {}), true);
  assert.strictEqual(api.filedBy(row(), 'DANATHAR', {}), true);
  assert.strictEqual(api.filedBy(row(), 'someone', {}), false);
  assert.strictEqual(api.filedBy(row({ author: '' }), 'danathar', {}), false);
  // Me resolves from ctx first …
  assert.strictEqual(api.filedBy(row({ author: 'clubanderson' }), '@me', me), true);
  assert.strictEqual(api.filedBy(row({ author: 'CLUBANDERSON' }), '@Me', me), true);
  assert.strictEqual(api.filedBy(row(), '@me', me), false);
  // … then window._hiveUser; nobody signed in → Me matches nothing.
  api.window._hiveUser = 'clubanderson';
  assert.strictEqual(api.filedBy(row({ author: 'ClubAnderson' }), '@me', {}), true);
  api.window._hiveUser = '';
  assert.strictEqual(api.filedBy(row({ author: 'clubanderson' }), '@me', {}), false);
});

test('Filed by select value keeps only matching filers, in either casing', () => {
  assert.strictEqual(api.matches(row(), filt({ filedBy: 'danathar' }), {}), true);
  assert.strictEqual(api.matches(row(), filt({ filedBy: 'other' }), {}), false);
  assert.strictEqual(api.matches(row({ author: 'clubanderson' }), filt({ filedBy: '@me' }), me), true);
  assert.strictEqual(api.matches(row(), filt({ filedBy: '@me' }), me), false);
  assert.strictEqual(api.matches(row(), filt({}), {}), true);
});

test('author:<login> search shortcut filters by filer, and composes with title words', () => {
  assert.strictEqual(api.matches(row(), filt({ q: 'author:danathar' }), {}), true);
  assert.strictEqual(api.matches(row(), filt({ q: 'author:nobody' }), {}), false);
  assert.strictEqual(api.matches(row(), filt({ q: 'AUTHOR:DANATHAR' }), {}), true);
  assert.strictEqual(api.matches(row(), filt({ q: 'author:danathar crash' }), {}), true);
  assert.strictEqual(api.matches(row(), filt({ q: 'author:danathar serenity' }), {}), false);
  assert.strictEqual(api.matches(row(), filt({ q: 'crash author:danathar' }), {}), true);
  assert.strictEqual(api.matches(row({ author: 'clubanderson' }), filt({ q: 'author:@me' }), me), true);
  assert.strictEqual(api.matches(row({ author: 'clubanderson' }), filt({ q: 'author:@me' }), {}), false);
});

test('Filed by combines with Kind and Needs attention (every active filter must pass)', () => {
  const mine = row({ author: 'clubanderson', _att: true });
  assert.strictEqual(api.matches(mine, filt({ kind: 'issue', filedBy: '@me', attention: true }), me), true);
  assert.strictEqual(api.matches(row({ kind: 'pr', author: 'clubanderson', _att: true }), filt({ kind: 'issue', filedBy: '@me' }), me), false);
  assert.strictEqual(api.matches(row({ author: 'clubanderson' }), filt({ filedBy: '@me', attention: true }), me), false);
  assert.strictEqual(api.matches(mine, filt({ filedBy: 'danathar', attention: true }), me), false);
});

test('filedBy counts as an active filter: badge count and sheet count', () => {
  assert.strictEqual(api.active(filt({})), false);
  assert.strictEqual(api.active(filt({ filedBy: '@me' })), true);
  assert.strictEqual(api.sheetCount(filt({})), 0);
  assert.strictEqual(api.sheetCount(filt({ filedBy: 'danathar' })), 1);
  assert.strictEqual(api.sheetCount(filt({ filedBy: 'danathar', author: 'human', q: 'x' })), 3);
});

test('toolbar and plumbing carry the Filed by control', () => {
  assert.match(html, /<select id="activity-monitor-filed-by" class="ham-select" data-ux-tier="beginner" data-change-action="hamFilter" data-arg0="filedBy"/);
  assert.match(html, /case 'filedBy': f\.filedBy = value \|\| ''; break;/);
  assert.match(html, /setVal\('activity-monitor-filed-by', f\.filedBy\);/);
  assert.match(html, /'author', 'filedBy', 'acted'/);
  assert.match(html, /ctx\.viewerLogin = \(typeof window !== 'undefined' && window\._hiveUser\) \|\| '';/);
  assert.match(html, /if \(viewer\) want \+= `<option value="@me"/, 'Me offered only when signed in');
});
