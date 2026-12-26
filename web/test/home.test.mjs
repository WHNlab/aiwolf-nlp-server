import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

const source = await readFile(new URL('../static/home.js', import.meta.url));
const { selectedAgentCount, showPresets } = await import('data:text/javascript;base64,' + source.toString('base64'));

test('人数のラジオが無くても参照で失敗しない', () => {
  const formData = value => class { get() { return value; } };
  assert.equal(selectedAgentCount({}, formData(null)), 5);
  assert.equal(selectedAgentCount({}, formData('9')), 9);
});

test('プリセットが無ければ作成を無効にして再試行を出す', () => {
  const el = { cards: {}, submit: {}, retry: {} };
  showPresets([], el);
  assert.equal(el.submit.disabled, true);
  assert.equal(el.retry.hidden, false);
  showPresets([{ agent_count: 5, mode: 'turn' }], el);
  assert.equal(el.submit.disabled, false);
  assert.equal(el.retry.hidden, true);
  assert.match(el.cards.innerHTML, /value="5" checked/);
});

// DOMなしで画面全体は動かせないため、登録順はソースで確認する。
test('送信ハンドラは入力欄の初期化より先に登録する', async () => {
  const app = await readFile(new URL('../static/cover.js', import.meta.url), 'utf8');
  const first = app.indexOf('  addRentalAgent();\n');
  for (const handler of ["$('#create-form').onsubmit", "$('#open-form').onsubmit"]) {
    assert.ok(app.indexOf(handler) > 0 && app.indexOf(handler) < first, handler);
  }
  assert.doesNotMatch(app, /agent_count\.value/);
});
