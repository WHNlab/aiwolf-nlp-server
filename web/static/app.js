import { closeAvatar } from './avatar.js?v=__ASSET_VERSION__';
import { rentalCaps, refreshRentalCaps, rentalLimit, $, app, viewBadge, connBadge, headerRoom, state, rentalNameLimit, rentalNameLength, validateRentalName, bindRentalNameCounter, api, updateViewBadge, escapeHtml } from './common.js?v=__ASSET_VERSION__';
import { createFeed, CONNECTION_LABEL } from './feed.js?v=__ASSET_VERSION__';
import { renderHome, stopHome } from './cover.js?v=__ASSET_VERSION__';
import { renderLobby, stopLobby } from './waiting.js?v=__ASSET_VERSION__';
import { joinFormMode } from './lobby.js?v=__ASSET_VERSION__';
import { renderMatch, matchUI, destroyMatch } from './match.js?v=__ASSET_VERSION__';
import { isHiddenControlEvent, REPLAYABLE_STATUS } from './replay.js?v=__ASSET_VERSION__';
import { clearMuse } from './muse.js?v=__ASSET_VERSION__';
import { initSound, play, cues } from './sound.js?v=__ASSET_VERSION__';
let feed = null;
function route() {
  const revision = ++state.revision;
  stopUpdates();
  stopHome();
  stopLobby();
  window.scrollTo(0,0);
  clearMuse();
  closeAvatar();
  state.room = null;
  state.catchingUp = false;
  state.composingField = null;
  state.pendingAdvice = null;
  headerRoom.textContent = '';
  document.body.classList.remove('connection-lost');
  viewBadge.hidden = connBadge.hidden = true;
  app.replaceChildren();
  destroyMatch();
  app.onclick = null;
  const h = location.hash || '#/';
  const m = h.match(/^#\/rooms\/([A-Za-z0-9]+)$/);
  if (m && m[1] !== 'new') return renderRoom(m[1], revision);
  return renderHome(revision);
}

async function renderRoom(roomId, revision = state.revision) {
  stopUpdates();
  document.body.dataset.page = 'room';
  state.events = [];
  state.cursor = 0;
  state.quietSeq = 0;
  let data;
  try { data = await api('/api/v1/rooms/' + roomId); }
  catch (e) {
    if (revision !== state.revision) return;
    if (e.status === 404) return showRoomGone();
    return showLoadError(roomId, revision, false);
  }
  if (revision !== state.revision) return;
  state.room = data;
  headerRoom.textContent = data.name;
  if (!REPLAYABLE_STATUS.includes(data.status)) updateViewBadge(data.viewer);

  if (joinFormMode(data)) {
    if (!await refreshRentalCaps(revision)) return;
    renderJoin(data);
    return subscribeEvents(roomId);
  }
  try { await refreshHistory(roomId, 0); }
  catch (_) {
    if (revision !== state.revision) return;
    if (['finished','aborted'].includes(data.status)) return showLoadError(roomId, revision, true);
    // 対戦中なら通知の再接続時に再取得する。
  }
  if (revision !== state.revision) return;
  renderRoomView(data);
  if (['waiting', 'starting', 'running'].includes(data.status)) subscribeEvents(roomId);
  else { connBadge.hidden = true; document.body.classList.remove('connection-lost'); }
}

function syncJoinCapacity(data) {
  const form = $('#join-form');
  const option = form?.querySelector('input[value=rental]');
  if (!option) return;
  const available = rentalLimit(rentalCaps, data.agent_count, data.mode) > 0;
  option.disabled = !available && !option.checked;
  $('button[type=submit]',form).disabled = form.hasAttribute('aria-busy') || (option.checked && !available);
  const status = $('#join-rental-status');
  status.hidden = available || (!option.checked && !rentalCaps.full);
  status.textContent = rentalCaps.full ? 'レンタルAIは全枠使用中です。自分のAIで参加するか、観戦してください。'
    : rentalCaps.reason || 'レンタルAIは現在利用できません。';
}

function renderJoin(data, name = '') {
  stopLobby();
  clearMuse();
  closeAvatar();
  state.pendingAdvice = state.composingField = null;
  const rentalOK = rentalLimit(rentalCaps, data.agent_count, data.mode) > 0;
  app.innerHTML = `
    <div class="page"><div class="paper panel" style="max-width:560px;margin:0 auto">
      <span class="sticky">${escapeHtml(data.name)}</span>
      <h2 style="margin-top:14px">このルームに入室</h2>
      <p class="field-hint">参加AI数: ${data.agent_count}人 / 接続済み <span id="join-connected">${data.connected}</span></p>
      <p class="field-hint">試合が始まると、このまま名前を入力せずに公開視点で観戦できます。</p>
      <p class="field-hint" id="join-rental-status" role="status" hidden></p>
      <form id="join-form">
        <label class="field"><span class="field-label">あなたの名前</span>
          <input type="text" name="name" maxlength="24" required placeholder="例: ゆうき">
        </label>
        ${joinFormMode(data) === 'open' ? `<div class="field"><span class="field-label">参加方法</span>
          <div class="radio-cards">
            <label class="radio-card"><input type="radio" name="mode" value="rental" ${rentalOK ? '' : 'disabled'}>
              <span class="card-inner">レンタルAI<small>設定なしで参加</small></span></label>
            <label class="radio-card"><input type="radio" name="mode" value="participate" checked>
              <span class="card-inner">自分のAI / Muse</span></label>
            <label class="radio-card"><input type="radio" name="mode" value="spectate">
              <span class="card-inner">観戦のみ</span></label>
          </div>
          <div id="rental-fields-join" class="rental-fields" ${rentalOK ? '' : 'hidden'}>
            <label class="field"><span class="field-label">Bot名（チーム名・6文字以内）</span>
              <input type="text" name="rental_name" placeholder="例: シオン">
              <small class="field-hint" id="join-rental-name-counter">0 / 6</small>
            </label>
            <div class="field"><span class="field-label">カスタムSKILL <small class="field-hint-inline">性格・話し方・戦い方の希望（任意）</small></span>
              <textarea name="rental_skill" rows="3" maxlength="200" placeholder="例: 穏やかな口調で、発言の矛盾と投票先を重視してください。怪しい人にもまず質問し、根拠を短く説明してください。"></textarea>
              <div class="skill-footer"><span class="skill-examples">
                <button type="button" class="btn btn--tiny skill-example" data-skill="慎重に推理する口調で、根拠を述べてから結論を出します。焦って吊り先を決めず、矛盾点を質問で確かめます。">慎重派</button>
                <button type="button" class="btn btn--tiny skill-example" data-skill="積極的に意見を出す口調で、怪しい人にははっきり投票します。率先して議論を引っ張ります。">積極派</button>
                <button type="button" class="btn btn--tiny skill-example" data-skill="聞き役に回る口調で、他者の発言を整理して質問します。目立たないが、投票は筋を通します。">聞き役</button>
              </span><span class="skill-counter" id="join-skill-counter">0 / 200</span></div>
            </div>
          </div>
        </div>` : '<p class="field-hint">現在は空席がありません。観戦者として入室できます。</p><input type="hidden" name="mode" value="spectate">'}
        <div id="join-error" class="field-error" hidden></div>
        <button class="btn btn--primary btn--large" type="submit" style="width:100%">入室する</button>
      </form>
    </div></div>`;
  const jf = $('#join-form');
  jf.name.value = name || data.viewer.user_name || '';
  const skillLimit = rentalCaps.max_skill_length || 200;
  if (jf.mode) {
    const syncJoinRental = () => {
      syncJoinCapacity(data);
      const show = jf.mode.value === 'rental';
      jf.name.required = jf.mode.value !== 'spectate';
      jf.name.placeholder = jf.name.required ? '例: ゆうき' : '観戦のみなら省略可';
      const rf = $('#rental-fields-join');
      if (rf) rf.hidden = !show;
      if (jf.rental_name) {
        jf.rental_name.disabled = !show;
        validateRentalName(jf.rental_name, show);
      }
    };
    jf.addEventListener('change', syncJoinRental);
    syncJoinRental();
    if (jf.rental_skill) {
      jf.rental_skill.addEventListener('input', () => {
        $('#join-skill-counter').textContent = [...jf.rental_skill.value].length + ' / ' + skillLimit;
      });
      jf.querySelectorAll('.skill-example').forEach(b => b.onclick = () => {
        jf.rental_skill.value = b.dataset.skill;
        $('#join-skill-counter').textContent = [...jf.rental_skill.value].length + ' / ' + skillLimit;
      });
    }
    if (jf.rental_name) bindRentalNameCounter(jf.rental_name, $('#join-rental-name-counter'));
  }
  $('#join-form').onsubmit = async (e) => {
    e.preventDefault();
    const f = e.target;
    const err = $('#join-error');
    err.hidden = true;
    const isRental = f.mode.value === 'rental';
    if (f.hasAttribute('aria-busy') || (isRental && !rentalLimit(rentalCaps, data.agent_count, data.mode))) return;
    if (isRental && rentalNameLength(f.rental_name.value) > rentalNameLimit) {
      err.textContent = 'Bot名（チーム名）は6文字以内で入力してください';
      err.hidden = false;
      return;
    }
    if (isRental && [...f.rental_skill.value].length > skillLimit) {
      err.textContent = 'カスタムSKILLは' + skillLimit + '文字以内で入力してください';
      err.hidden = false;
      return;
    }
    const revision = state.revision;
    const submit = f.querySelector('button[type="submit"]');
    f.setAttribute('aria-busy','true');
    submit.disabled = true;
    try {
      const out = await api(`/api/v1/rooms/${data.room_id}/join`, {
        method: 'POST',
        body: JSON.stringify({
          name: f.name.value.trim() || (f.mode.value === 'spectate' ? '観戦者' : ''),
          mode: isRental ? 'participate' : f.mode.value,
          agent_source: isRental ? 'rental' : 'external',
          rental_name: isRental ? f.rental_name.value : '',
          rental_skill: isRental ? f.rental_skill.value : '',
        }),
      });
      if (revision !== state.revision || !f.isConnected) return;
      stopUpdates();
      state.room = out;
      try { await refreshHistory(out.room_id, 0); } catch (_) { /* 通知の再接続時に再取得する */ }
      if (revision !== state.revision) return;
      renderRoomView(out);
      if (['waiting', 'starting', 'running'].includes(out.status)) subscribeEvents(out.room_id);
    } catch (ex) {
      if (!f.isConnected) return;
      err.textContent = ex.message;
      err.hidden = false;
      f.removeAttribute('aria-busy');
      submit.disabled = false;
      syncJoinCapacity(data);
    }
  };
}

async function refreshHistory(roomId, cursor, current = null) {
  const revision = state.revision;
  const d = await api(`/api/v1/rooms/${roomId}/history?cursor=${cursor}`);
  if (revision !== state.revision || state.room?.room_id !== roomId || (current && !current.active)) return 0;
  if (!Array.isArray(d.events) || !Number.isInteger(d.cursor)) throw Error('履歴を読み込めませんでした');
  // 「Over」は会話ではなくターン終了の制御語なので、表示用の履歴からだけ除く。
  const incoming = (d.events || []).filter(e => !isHiddenControlEvent(e));
  if (cursor === 0) state.events = incoming;
  else state.events.push(...incoming);
  state.cursor = d.cursor;
  return incoming.length;
}

function renderClosed(data) {
  destroyMatch();
  app.onclick = null;
  viewBadge.hidden = true;
  document.body.dataset.page = 'room';
  app.innerHTML = `<div class="page"><div class="paper panel empty"><h2>このルームは閉室しました</h2><p>${escapeHtml(data.abort_reason || '試合は開始されませんでした。')}</p><div class="steps"><a class="btn btn--primary" href="#/quick">クイック参加</a><a class="btn" href="#/">表紙</a></div></div></div>`;
}

function renderRoomView(data, hasNewEvents = false, previousRoom = null) {
  if (data.status !== 'waiting') { stopLobby(); closeAvatar(); }
  // 閉室は試合前なので、結果カードやリプレイの選択を出さない。
  if (data.status === 'closed') return renderClosed(data);
  if (!['waiting','starting'].includes(data.status)) return renderMatch(data, hasNewEvents, previousRoom);
  if (!REPLAYABLE_STATUS.includes(data.status)) updateViewBadge(data.viewer);
  renderLobby(data, renderRoomView);
}

function stopUpdates() {
  if (!feed) return;
  feed.active = false;
  feed.conn.close();
  feed = null;
  state.sync = state.switchView = null;
}

function showLoadError(roomId, revision, history) {
  stopUpdates();
  stopLobby();
  closeAvatar();
  clearMuse();
  destroyMatch();
  app.onclick = null;
  viewBadge.hidden = connBadge.hidden = true;
  document.body.dataset.page = 'room';
  document.body.classList.remove('connection-lost');
  app.innerHTML = `<section class="page"><div class="paper panel empty">
    <h2 role="alert">${history ? '対戦記録' : 'ルーム'}を読み込めませんでした</h2>
    <p>通信を確認し、少し待ってからもう一度お試しください。</p>
    <div class="steps"><button class="btn btn--primary" id="retry-history">再読み込み</button><a class="btn" href="#/">表紙へ</a></div>
  </div></section>`;
  const retry = $('#retry-history');
  retry.focus({preventScroll:true});
  retry.onclick = () => {
    if (state.revision !== revision) return;
    retry.disabled = true;
    retry.textContent = '読み込み中…';
    renderRoom(roomId,revision);
  };
}

function showRoomGone() {
  stopUpdates();
  stopLobby();
  clearMuse();
  closeAvatar();
  destroyMatch();
  state.room = null;
  state.composingField = null;
  state.pendingAdvice = null;
  app.onclick = null;
  headerRoom.textContent = '';
  viewBadge.hidden = true;
  connBadge.hidden = true;
  document.body.classList.remove('connection-lost');
  document.body.dataset.page = 'room';
  app.innerHTML = '<div class="page"><div class="paper panel empty"><p>ルームが見つかりません</p><a class="btn" href="#/">トップへ戻る</a></div></div>';
}

function roomViewKey(data) {
  if (!data) return '';
  return JSON.stringify([data.name, data.status, data.connected, data.day, data.seats,
    data.viewer, data.private_agent, data.roles, data.win_side, data.abort_reason, data.progress, data.waiting_deadline]);
}

async function syncRoom(current) {
  if (!current.active || state.room?.room_id !== current.roomId) return;
  if (current.syncing) { current.queued = true; return; }
  current.syncing = true;
  try {
    do {
      current.queued = false;
      const reload = current.reload;
      current.reload = false;
      const fresh = await api('/api/v1/rooms/' + current.roomId);
      if (!current.active || state.room?.room_id !== current.roomId) return;
      // 別タブで退室した場合、無効になった案内や前の席の履歴を残さない。
      const formMode = joinFormMode(fresh);
      if (formMode) {
        const previousMode = joinFormMode(state.room);
        const input = $('#join-form [name=name]');
        state.room = fresh;
        state.events = [];
        state.cursor = 0;
        setConnection(current.conn.isOpen() ? 'live' : 'polling', false);
        updateViewBadge(fresh.viewer);
        if (!input || previousMode !== formMode) {
          destroyMatch();
          renderJoin(fresh, input?.value);
        } else {
          $('#join-connected').textContent = fresh.connected;
        }
        if (formMode === 'open' && Date.now() >= current.nextCaps) {
          current.nextCaps = Date.now() + 9000;
          refreshRentalCaps(state.revision).then(updated => {
            if (updated && current.active) syncJoinCapacity(fresh);
          });
        }
        continue;
      }
      if (state.room.viewer.own_seat && !fresh.viewer.own_seat) {
        // 別タブで戦績を切り替えた直後に通信が途切れても、以前の席の情報を残さない。
        destroyMatch();
        clearMuse();
        app.replaceChildren();
        return renderRoom(current.roomId);
      }
      const viewChanged = state.room.viewer.view_mode !== fresh.viewer.view_mode || state.room.viewer.own_seat !== fresh.viewer.own_seat || state.room.viewer.user_id !== fresh.viewer.user_id || state.room.day !== fresh.day || state.room.status !== fresh.status;
      const changed = roomViewKey(state.room) !== roomViewKey(fresh);
      let newEvents = 0;
      if (reload || viewChanged || fresh.cursor > state.cursor) {
        try {
          newEvents = await refreshHistory(current.roomId, reload || viewChanged ? 0 : state.cursor, current);
        } catch (error) {
          if (!current.active) return;
          if (['finished','aborted'].includes(fresh.status)) return showLoadError(current.roomId, state.revision, true);
          current.reload = true;
          throw error;
        }
        if (!current.active) return;
      }
      const previousRoom = state.room;
      state.room = fresh;
      setConnection(current.conn.isOpen() ? 'live' : 'polling', !(changed || newEvents));
      headerRoom.textContent = fresh.name;
      const silent = current.catchingUp || document.hidden;
      if (silent) state.quietSeq = state.cursor;
      for (const cue of cues(previousRoom, fresh, silent)) play(cue);
      state.catchingUp = current.catchingUp;
      if (changed) renderRoomView(fresh, newEvents > 0, previousRoom);
      else if (newEvents && matchUI) renderMatch(fresh, true);
      state.catchingUp = current.catchingUp = false;
      if (['finished', 'aborted', 'closed'].includes(fresh.status)) {
        stopUpdates();
        connBadge.hidden = true;
        return;
      }
    } while (current.queued);
  } catch (e) {
    if (!current.active) return;
    if (e.status === 404) return showRoomGone();
    setConnection('off');
    // SSEの再接続または定期確認で再試行する。既存の表示は残す。
  } finally {
    current.syncing = false;
  }
}

function subscribeEvents(roomId) {
  stopUpdates();
  const current = { roomId, catchingUp: true, active: true, syncing: false, queued: false, conn: null, nextCaps:Date.now()+9000 };
  feed = current;
  state.sync = () => { current.reload = true; syncRoom(current); };
  state.switchView = async mode => {
    await api(`/api/v1/rooms/${roomId}/perspective`, {method:'POST', body:JSON.stringify({mode})});
    if (current.active) state.sync();
  };
  connBadge.hidden = false;
  setConnection('live');
  current.conn = createFeed(`/api/v1/rooms/${roomId}/events`, {
    onSync: () => syncRoom(current),
    onOpen: () => {
      current.catchingUp = true;
      setConnection('live');
      syncRoom(current);
    },
    onDisconnect: () => {
      current.catchingUp = true;
      setConnection('off');
    },
  });
}

function setConnection(mode, render = true) {
  const connected = mode !== 'off';
  const changed = document.body.classList.contains('connection-lost') === connected;
  connBadge.textContent = CONNECTION_LABEL[mode];
  connBadge.classList.toggle('off', !connected);
  document.body.classList.toggle('connection-lost', !connected);
  if (changed && render && matchUI && state.room) renderMatch(state.room);
}

if (globalThis.document) {
  initSound();
  document.addEventListener('visibilitychange', () => {
    document.body.classList.toggle('tab-hidden', document.hidden);
    if (!document.hidden && feed) { feed.catchingUp = true; syncRoom(feed); }
  });
  app.addEventListener('compositionstart', e => { state.composingField = e.target; });
  app.addEventListener('compositionend', () => {
    state.composingField = null;
    // 確定した文字が入力欄へ反映されてから、保留した更新を描く。
    setTimeout(() => { if (state.room && ($('#room-grid') || matchUI)) renderRoomView(state.room); });
  });
  window.addEventListener('hashchange', route);
  window.addEventListener('pagehide', stopUpdates);
  // 戻る操作でページが復元された場合は、片付けた接続を張り直す。
  window.addEventListener('pageshow', e => { if (e.persisted) route(); });
  // Go側で配信する直接URLからも、通常の画面遷移と同じ部屋を開く。
  if (/^\/rooms\/[A-Za-z0-9]+$/.test(location.pathname)) {
    history.replaceState(history.state, '', '/' + (location.hash || '#' + location.pathname));
  }
  route();
}
