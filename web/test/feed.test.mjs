import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

const load = async path => import('data:text/javascript;base64,' + (await readFile(new URL(path, import.meta.url))).toString('base64'));
const { createFeed, reconnectDelay, CONNECTION_LABEL } = await load('../static/feed.js');

function fakeEnv() {
  const env = { sources: [], timeouts: new Map(), intervals: new Map(), id: 0 };
  env.EventSource = class {
    constructor() { this.readyState = 0; this.listeners = {}; env.sources.push(this); }
    addEventListener(type, fn) { this.listeners[type] = fn; }
    close() { this.readyState = 2; }
  };
  env.setTimeout = (fn, ms) => { env.timeouts.set(++env.id, { fn, ms }); return env.id; };
  env.clearTimeout = id => env.timeouts.delete(id);
  env.setInterval = fn => { env.intervals.set(++env.id, fn); return env.id; };
  env.clearInterval = id => env.intervals.delete(id);
  env.fire = () => { const [[id, t]] = env.timeouts; env.timeouts.delete(id); t.fn(); return t.ms; };
  return env;
}
const noop = { onSync() {}, onOpen() {}, onDisconnect() {} };
const fail = (source, readyState) => { source.readyState = readyState; source.onerror(); };

test('閉じた接続は間隔を延ばして作り直し、二重に接続しない', () => {
  const env = fakeEnv();
  const feed = createFeed('/events', noop, env);
  fail(env.sources[0], 0);
  assert.equal(env.timeouts.size, 0, '自動再接続中は作り直さない');
  fail(env.sources[0], 2);
  fail(env.sources[0], 2);
  assert.equal(env.timeouts.size, 1);
  assert.equal(env.fire(), 1000);
  fail(env.sources[1], 2);
  assert.equal(env.fire(), 2000);
  assert.equal(env.sources.length, 3);
  env.sources[2].readyState = 1;
  env.sources[2].onopen();
  assert.equal(feed.isOpen(), true);
  fail(env.sources[2], 2);
  assert.equal(env.fire(), 1000, '接続できたら間隔を戻す');
  assert.equal(reconnectDelay(20), 30000);
});

test('片付けるとタイマーと接続が残らない', () => {
  const env = fakeEnv();
  let syncs = 0;
  const feed = createFeed('/events', { ...noop, onSync: () => syncs++ }, env);
  fail(env.sources[0], 2);
  feed.close();
  assert.equal(env.timeouts.size, 0);
  assert.equal(env.intervals.size, 0);
  const before = syncs;
  env.sources[0].listeners.room();
  assert.equal(syncs, before);
});

test('定期確認だけが成功する状態は更新待ちと区別する', () => {
  assert.notEqual(CONNECTION_LABEL.polling, CONNECTION_LABEL.off);
  assert.notEqual(CONNECTION_LABEL.polling, CONNECTION_LABEL.live);
});
