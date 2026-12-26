import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

const read = path => readFile(new URL(path, import.meta.url), 'utf8');
const source = await read('../static/lobby.js');
const { patchRegions, shareUrl, resultLabel, teamLabel } = await import('data:text/javascript;base64,' + Buffer.from(source).toString('base64'));
const app = (await Promise.all(['app','cover','waiting','seats','match'].map(n => read('../static/' + n + '.js')))).join('\n');

function region() {
  return { writes: 0, set innerHTML(_) { this.writes++; } };
}

test('他人の更新では内容の変わらない入力欄の領域を作り直さない', () => {
  const regions = { left: region(), right: region() };
  patchRegions(regions, { left: '1人', right: '<input>' });
  assert.deepEqual([...patchRegions(regions, { left: '2人', right: '<input>' })], ['left']);
  assert.equal(regions.right.writes, 1);
});

test('日本語変換中の領域は保留し、確定後に反映する', () => {
  const regions = { right: region() };
  patchRegions(regions, { right: '準備中' });
  patchRegions(regions, { right: '準備完了' }, () => true);
  assert.equal(regions.right.writes, 1);
  patchRegions(regions, { right: '準備完了' });
  assert.equal(regions.right.writes, 2);
});

test('clipboardが無くても観戦URLを手動でコピーできる', async () => {
  const shown = [];
  await shareUrl('http://192.168.0.2/#/rooms/A', { clipboard: undefined, notify: () => assert.fail(), ask: (_, url) => shown.push(url) });
  assert.deepEqual(shown, ['http://192.168.0.2/#/rooms/A']);
});

test('占い結果と勝利陣営を日本語にする', () => {
  assert.equal(resultLabel('WEREWOLF'), '人狼');
  assert.equal(resultLabel('HUMAN'), '人狼ではない');
  assert.equal(teamLabel('VILLAGER'), '村人陣営');
  assert.equal(teamLabel('NONE'), '');
  assert.doesNotMatch(app, /escapeHtml\(e\.(result|team)/);
  assert.match(app, /escapeHtml\(roleLabel\(k\)\)/);
});

// DOMなしで画面全体は動かせないため、app.js側の条件はソースで確認する。
test('入室と開始は画面移動後の応答を捨てる', () => {
  for (const path of ['/join`', '/start`']) {
    const at = app.indexOf(path);
    const after = app.slice(at, app.indexOf('renderRoomView(out)', at));
    assert.match(after, /if \(revision !== state\.revision\) return;/, path);
  }
});

test('セットアップへのリンクはトップを再描画しない', () => {
  assert.match(app, /a\[href="#ai-setup"\]'\)\.onclick = \(e\) => \{ e\.preventDefault\(\)/);
});

test('再生状態のドットはidで指定する', async () => {
  const css = await read('../static/match.css');
  assert.doesNotMatch(css, /\.replay-slot/);
  assert.match(css, /#replay-slot\.is-playing/);
});

test('タブの無い幅でも参加者一覧を隠さない', async () => {
  const css = await read('../static/style.css');
  const tablet = css.slice(css.indexOf('@media (max-width: 1199px)'), css.indexOf('@media (max-width: 767px)'));
  assert.doesNotMatch(tablet, /col-left \{ display: none/);
});

test('履歴は書き換え後のinnerHTMLではなく生成した文字列と比べる', async () => {
  const history = await read('../static/history.js');
  const { HistoryDrawer } = await import('data:text/javascript;base64,' + Buffer.from(history).toString('base64'));
  let writes = 0;
  const drawer = Object.create(HistoryDrawer.prototype);
  Object.assign(drawer, {
    events: [{ seq: 1, day: 1, type: 'talk' }],
    renderEvent: () => "<p>it's</p>",
    dialog: { querySelector: s => ({ value: s.includes('channel') ? 'all' : '' }) },
    scroller: { scrollTop: 0, getBoundingClientRect: () => ({ top: 0 }) },
    // ブラウザのように、読み出すと書いた値と異なる文字列を返す。
    list: { children: [], set innerHTML(_) { writes++; }, get innerHTML() { return '<normalized>'; } },
    updateCount() {},
  });
  drawer.render();
  drawer.render();
  assert.equal(writes, 1);
});

test('非公開の招待リンクに現在のページのクエリや余分なフラグメントを引き継がない', async () => {
  const { roomUrl } = await import('../static/lobby.js');
  const { rightPanelHtml } = await import('../static/owner.js');
  const data = {status:'waiting',viewer:{},seats:[],is_public:false};
  assert.equal(roomUrl('ABCD', 'https://game.example:8443/rooms/OLD?x=secret#/rooms/OLD?y=secret'), 'https://game.example:8443/#/rooms/ABCD');
  assert.match(rightPanelHtml(data), /非公開ルーム/);
  assert.doesNotMatch(rightPanelHtml(data), /公開してよい/);
  const copied = [];
  await shareUrl('https://game.example/#/rooms/A', {clipboard:{writeText:url=>copied.push(url)},notify:m=>copied.push(m),label:'観戦URL'});
  assert.deepEqual(copied,['https://game.example/#/rooms/A','観戦URLをコピーしました']);
});

test('空席のある待機室では観戦から参加に切替でき、退室と閉室は権限に合わせる', async () => {
  const { lobbyHtml } = await import('../static/waiting.js');
  const data = {status:'waiting',connected:1,agent_count:5,open_seats:3,viewer:{joined:true}};
  assert.match(lobbyHtml(data), /btn-take-seat/);
  assert.match(lobbyHtml(data), /btn-leave/);
  data.open_seats = 0;
  assert.doesNotMatch(lobbyHtml(data), /btn-take-seat/);
  data.open_seats = 1;
  data.viewer.own_seat = 's1';
  assert.doesNotMatch(lobbyHtml(data), /btn-take-seat|btn-close/);
  assert.match(lobbyHtml(data), /席を返して退室/);
  data.viewer.is_host = true;
  assert.match(lobbyHtml(data), /btn-close/);
  assert.doesNotMatch(lobbyHtml(data), /btn-leave/);
  data.status = 'starting';
  assert.doesNotMatch(lobbyHtml(data), /btn-take-seat|btn-start|btn-close|btn-leave/);
});

test('開始までの猶予は端末の時刻ではなくサーバー時刻から計算する', async () => {
  const { waitingDuration, waitingLabel } = await import('../static/lobby.js');
  const data = {waiting_deadline:'2026-12-26T10:10:00+09:00',server_time:'2026-12-26T01:00:00Z'};
  assert.equal(waitingDuration(data),600000);
  assert.equal(waitingDuration({}),null);
  assert.match(waitingLabel(600000), /10:00/);
  assert.match(waitingLabel(1), /0:01/);
  assert.match(waitingLabel(-1), /確認中/);
});

test('Viewer URLは待機中に参加方法を選べ、試合開始後は別端末でも直接観戦できる', async () => {
  const {joinFormMode} = await import('../static/lobby.js');
  const base = {viewer:{joined:false}, open_seats:2, status:'waiting'};
  assert.equal(joinFormMode(base), 'open');
  assert.equal(joinFormMode({...base,open_seats:0}), 'spectate');
  assert.equal(joinFormMode({...base,status:'starting'}), 'spectate');
  assert.equal(joinFormMode({...base,viewer:{joined:true}}), null);
  for (const status of ['running','finished','aborted','closed']) {
    assert.equal(joinFormMode({...base,status}), null);
  }
});
