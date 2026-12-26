import { avatarHtml } from './avatar.js?v=__ASSET_VERSION__';
import { notice, resultHtml } from './effects.js?v=__ASSET_VERSION__';
import { updateViewBadge, viewBadge, $, app, state, toast, roleLabel, escapeHtml } from './common.js?v=__ASSET_VERSION__';
import { stageHtml } from './tabletop.js?v=__ASSET_VERSION__';
import { HistoryDrawer } from './history.js?v=__ASSET_VERSION__';
import { REPLAYABLE_STATUS, visibleTimeline, replayTimeline, replayFrame, scenes, newerCount, phaseAt, bannerText, replayDelayFor, resumePosition, endedWhileWatching } from './replay.js?v=__ASSET_VERSION__';
import { receipt, resultLabel, teamLabel, shareUrl, roomUrl } from './lobby.js?v=__ASSET_VERSION__';
import { rightPanelHtml, bindOwner } from './owner.js?v=__ASSET_VERSION__';
import { play, eventCue } from './sound.js?v=__ASSET_VERSION__';
import { seatListHtml } from './seats.js?v=__ASSET_VERSION__';
function eventHtml(e) {
  const who = seatNameOf(e.from_idx);
  const to = seatNameOf(e.to_idx);
  switch (e.type) {
    case 'talk': return `<div class="talk-entry">${avatarHtml(matchUI.viewRoom.seats.find(s=>s.agent_idx===e.from_idx),e.expression || 'neutral')}
      <div class="body"><div class="talk-meta"><span class="talk-name">${escapeHtml(who)}</span></div>
      <div class="talk-text">${escapeHtml(displayTalkText(e.text))}</div>${speechButtons(e)}</div></div>`;
    case 'whisper': return `<div class="talk-entry event-whisper"><div class="avatar">🐺</div>
      <div class="body"><div class="talk-meta"><span class="talk-name">${escapeHtml(who)}</span><span>囁き</span></div>
      <div class="talk-text">${escapeHtml(displayTalkText(e.text))}</div>${speechButtons(e)}</div></div>`;
    case 'vote': return `<div class="event-sys">🗳 ${escapeHtml(who)} → ${escapeHtml(to)}</div>`;
    case 'attack_vote': return `<div class="event-sys event-whisper">🐺 ${escapeHtml(who)} → ${escapeHtml(to)}</div>`;
    case 'execute':
    case 'attack': return notice(e,seatNameOf) + (e.guarded && to ? `<p class="gold">★ 神視点 · 護衛成功 ${escapeHtml(to)}</p>` : '');
    case 'divine_result': return `<div class="event-sys">🔮 占い: ${escapeHtml(to)} → ${escapeHtml(resultLabel(e.result))}</div>`;
    case 'medium_result': return `<div class="event-sys">🕯 霊媒: ${escapeHtml(to)} → ${escapeHtml(resultLabel(e.result))}</div>`;
    case 'guard': return `<div class="event-sys">🛡 護衛: ${escapeHtml(who)} → ${escapeHtml(to)}</div>`;
    case 'game_start': return `<div class="event-sys">🚩 ${escapeHtml(e.text)}</div>`;
    case 'day': return '';
    case 'game_end': return `<div class="event-sys">🏁 ${escapeHtml(e.text)} ${escapeHtml(teamLabel(e.team))}</div>`;
    case 'owner_advice': return `<div class="consult-msg mine" style="align-self:stretch">${escapeHtml(e.text)}<div class="meta">あなた → AI</div></div>`;
    case 'owner_note': return `<div class="consult-msg ai" style="align-self:stretch">${escapeHtml(e.text)}<div class="meta">AI → あなた</div></div>`;
    default: return '';
  }
}

function displayTalkText(text) {
  if (text === 'Over') return '発言を終えました';
  if (text === 'Skip') return '発言を見送りました';
  return text || '';
}

function seatNameOf(idx) {
  if (idx == null || !state.room) return '';
  const s = state.room.seats.find(x => x.agent_idx === idx);
  return s ? (s.game_name || s.team_name || s.user_name || `Agent${idx}`) : `Agent${idx}`;
}



export let matchUI = null;
export function destroyMatch() {
  if (!matchUI) return;
  clearTimeout(matchUI.liveTimer);
  clearTimeout(matchUI.replayTimer);
  matchUI.history.destroy();
  matchUI.sheet.close();
  matchUI.sheet.remove();
  matchUI = null;
}

function chooseReplay(data) {
  destroyMatch();
  viewBadge.hidden = true;
  viewBadge.textContent = '';
  delete viewBadge.dataset.view;
  app.innerHTML = `<section class="paper panel choose"><span class="sticky">対戦記録</span><h1>${escapeHtml(data.name)}</h1>
    <p>どの視点で再生しますか？　途中でも変更できます。</p>
    <div class="steps"><button class="btn btn--primary" data-mode="player">推理しながら見る</button>
    <button class="btn gold" data-mode="god">★ 神視点で答え合わせ</button></div>
    <p class="field-hint">神視点では最初から全役職が見えます。</p></section>`;
  app.onclick = e => {
    const mode = e.target.closest('button')?.dataset.mode;
    if (!mode) return;
    renderMatch(data,false,null,mode);
    replayPlay(matchUI);
    $('[data-action="replay-toggle"]').focus({preventScroll:true});
  };
}

export function renderMatch(data, hasNewEvents = false, previousRoom = null, mode = null) {
  document.body.dataset.page = 'match';
  if (!matchUI || matchUI.roomId !== data.room_id) {
    if (REPLAYABLE_STATUS.includes(data.status) && !mode && !previousRoom) return chooseReplay(data);
    destroyMatch();
    app.innerHTML = `<div class="match-page"><div class="match-heading"><h1>${escapeHtml(data.name)}</h1><button class="btn btn--small" data-action="menu">ルーム ⋯</button></div>
      <div class="match-grid"><section class="match-main" aria-label="試合のテーブル"><div id="perspective"></div><div id="game-stage"></div><div id="phase-banner" role="status"></div><div id="replay-slot"></div><div id="notice"></div><div id="current-speech"></div><div id="match-result"></div></section><aside class="owner-dock"><div id="owner-panel"></div></aside></div>
      <nav class="match-actions" aria-label="観戦メニュー"><button class="btn btn--primary" data-action="history">▤ 履歴をひらく</button>${data.viewer.own_seat ? '<button class="btn owner-open" data-action="owner">自分のAI</button>' : ''}</nav></div>`;
    const sheet = document.createElement('dialog');
    sheet.className = 'game-sheet';
    sheet.setAttribute('aria-labelledby', 'game-sheet-title');
    sheet.innerHTML = `<header class="sheet-heading"><h2 id="game-sheet-title"></h2><button class="btn sheet-close">閉じる ×</button></header><div class="sheet-body"></div>`;
    document.body.append(sheet);
    const history = new HistoryDrawer({ renderEvent: eventHtml, seatName: seatNameOf });
    matchUI = { roomId: data.room_id, history, sheet, ownerKey: '', stageKey: '', speechKey: '', lastTalk: null, god: mode === 'god', status: previousRoom?.status || data.status, channel: 'talk', panel: '', trigger: null, previousRoom, viewRoom: null, viewEvents: [], pos: 0, mode: mode ? 'replay' : 'live', liveTimer: null, replayTimer: null, replay: { playing: false, speed: 1 }, bannerKey: '', resultKey: null };
    history.dialog.addEventListener('click', e => {
      const button = e.target.closest('[data-action]');
      if (!button) return;
      history.dialog.close();
      handleMatchClick(e);
    });
    sheet.querySelector('.sheet-close').onclick = () => sheet.close();
    sheet.addEventListener('close', () => {
      if (!matchUI || matchUI.sheet !== sheet) return;
      const owner = sheet.querySelector('#owner-panel');
      if (owner) $('.owner-dock')?.append(owner);
      matchUI.panel = '';
      if (matchUI.trigger?.isConnected) matchUI.trigger.focus({ preventScroll: true });
    });
    app.onclick = handleMatchClick;
  }
  const ui = matchUI;
  const replayable = REPLAYABLE_STATUS.includes(data.status);
  const allEvents = visibleTimeline(state.events);
  const timeline = replayable ? replayTimeline(allEvents,ui.god) : allEvents;
  ui.pos = resumePosition(ui.timeline, ui.pos, timeline, data.status);
  ui.timeline = timeline;
  ui.total = timeline.length;

  if (endedWhileWatching(ui.status, data.status)) {
    clearTimeout(ui.liveTimer);
    ui.liveTimer = null;
    ui.mode = 'replay';
    ui.pos = ui.total;
    ui.pin = null;
  }
  const { room: view, events } = replayable ? replayFrame(data,timeline,ui.pos,ui.god,allEvents) : {room:data,events:timeline.slice(0,ui.pos)};
  ui.viewEvents = events;
  ui.viewRoom = view;
  updateViewBadge(view.viewer);
  const perspective = $('#perspective');
  const key = view.viewer.can_switch_perspective ? view.viewer.perspective : '';
  if (perspective.dataset.key !== key) {
    perspective.dataset.key = key;
    perspective.innerHTML = !key ? '' : `<section class="paper panel"><strong>自分のAIは死亡しました</strong>
      <div class="steps"><button class="btn" data-view="player" aria-pressed="${key === 'player'}">推理を続ける</button>
      <button class="btn gold" data-view="god" aria-pressed="${key === 'god'}">★ 神視点で全役職を見る（ネタバレ）</button></div></section>`;
  }
  const bulletin = events.findLast(e => ['attack','execute'].includes(e.type));
  const news = $('#notice');
  if (news.dataset.seq !== String(bulletin?.seq)) {
    news.dataset.seq = String(bulletin?.seq);
    news.innerHTML = bulletin ? notice(bulletin,seatNameOf) : '';
  }
  const latest = events.findLast(e => e.type === 'talk');
  const online = !document.body.classList.contains('connection-lost');
  const stageKey = JSON.stringify([view.seats, view.progress, view.status, view.day, view.viewer?.own_seat, latest?.seq, online, ui.pos]);
  if (ui.stageKey !== stageKey) {
    const activeSeat = document.activeElement?.dataset.seatId;
    const phaseChanged = ui.previousRoom?.progress?.phase !== view.progress?.phase;
    const animate = (hasNewEvents || phaseChanged || replayable) && !!ui.previousRoom && !document.hidden && (online || replayable) && !state.catchingUp;
    const talkChanged = ui.lastTalk !== null && latest?.seq !== ui.lastTalk;
    $('#game-stage').innerHTML = stageHtml(view, events, { connected: online, animate, talkChanged, previousRoom: ui.previousRoom });
    if (activeSeat) [...$('#game-stage').querySelectorAll('[data-seat-id]')].find(el => el.dataset.seatId === activeSeat)?.focus({ preventScroll: true });
    ui.stageKey = stageKey;
    showPhaseBanner(ui, view);
  }
  ui.lastTalk = latest?.seq ?? null;
  ui.previousRoom = view;
  renderCurrentSpeech();
  updateOwnerPanel(view);
  ui.history.update(events, view);
  if (ui.panel === 'seat') renderSeatDetail(ui.seatId);
  if (ui.panel === 'menu') renderRoomMenu();
  // 勝敗は再生が最後まで進んでから表示する（ライブはリアルタイムどおり）。
  const resultReady = !replayable || ui.pos >= ui.total;
  const resultKey = resultReady && replayable ? `${data.status}:${data.win_side}:${data.abort_reason || ''}` : null;
  if (ui.resultKey !== resultKey) {
    ui.resultKey = resultKey;
    $('#match-result').innerHTML = resultKey ? resultHtml(data) : '';
    if (resultKey) {
      state.nextName = data.viewer.user_name;
      if (!document.hidden) $('#match-result').scrollIntoView({ block: 'start' });
    }
  }
  ui.status = data.status;
  if (!replayable) armLiveTicker(ui);
  else if (resultReady) ui.replay.playing = false;
  updateReplayBar(ui, data);
}

// フェーズや日付が変わったタイミングで、テーブル上に短い進行バナーを重ねる。
function showPhaseBanner(ui, room) {
  const banner = $('#phase-banner');
  if (!banner) return;
  const e = ui.viewEvents[ui.viewEvents.length - 1];
  const phase = room.progress?.phase || '';
  const day = room.day ?? e?.day ?? 0;
  const key = `${phase}:${day}`;
  if (ui.bannerKey === key) return;
  ui.bannerKey = key;
  const label = e?.type === 'game_start' || e?.type === 'day'
    ? bannerText(e, day)
    : (phase === 'day_discussion' ? `${day}日目 · 昼・議論` : phase === 'day_vote' ? '昼・投票' : phase === 'day_result' ? '昼・結果' : phase === 'night' ? '夜' : phase === 'finished' ? 'ゲーム終了' : '');
  banner.textContent = label;
  banner.classList.remove('show');
  void banner.offsetWidth; // 連続したフェーズ切替でも毎回アニメーションを再生する
  if (label) banner.classList.add('show');
}

// ---- ライブの適度な間 ----
// SSEでまとめて届いたイベントをそのまま描画せず、短い間隔で順に流す。
function armLiveTicker(ui) {
  if (ui.mode !== 'live' || ui.pos >= ui.total || ui.liveTimer) return;
  ui.liveTimer = setTimeout(() => {
    ui.liveTimer = null;
    if (!matchUI || matchUI !== ui || ui.mode !== 'live' || ui.pos >= ui.total) return;
    play(eventCue(ui.timeline[ui.pos], state.quietSeq));
    ui.pos++;
    renderMatch(state.room, true);
  }, ui.pos === 0 ? 200 : 450);
}

// ---- 終了試合の再生 ----
function replayStepAhead(ui) {
  const prev = ui.timeline[ui.pos - 1];
  const e = ui.timeline[ui.pos];
  const phaseChanged = !!e && phaseAt(ui.timeline, ui.pos + 1) !== phaseAt(ui.timeline, ui.pos);
  return replayDelayFor(prev, e, phaseChanged, ui.replay.speed);
}

function replaySeek(ui, pos, { autoplay = false } = {}) {
  ui.mode = 'replay';
  ui.pos = Math.max(0, Math.min(pos, ui.total));
  clearTimeout(ui.liveTimer);
  ui.liveTimer = null;
  ui.replay.playing = false;
  clearTimeout(ui.replayTimer);
  ui.replayTimer = null;
  if (autoplay && ui.pos < ui.total) replayPlay(ui);
  else renderMatch(state.room, true);
}

function replayPlay(ui) {
  ui.mode = 'replay';
  if (ui.pos >= ui.total) ui.pos = 0;
  if (ui.total === 0) { ui.replay.playing = false; renderMatch(state.room, true); return; }
  ui.replay.playing = true;
  clearTimeout(ui.replayTimer);
  scheduleReplay(ui);
  renderMatch(state.room, true);
}

function replayPause(ui) {
  ui.replay.playing = false;
  clearTimeout(ui.replayTimer);
  ui.replayTimer = null;
  renderMatch(state.room, true);
}

function scheduleReplay(ui) {
  if (!ui.replay.playing || ui.pos >= ui.total) return;
  ui.replayTimer = setTimeout(() => {
    ui.replayTimer = null;
    if (!matchUI || matchUI !== ui || !ui.replay.playing) return;
    play(eventCue(ui.timeline[ui.pos]));
    ui.pos++;
    if (ui.pos === ui.total && state.room.status === 'finished') play('finish');
    renderMatch(state.room, true);
    scheduleReplay(ui);
  }, replayStepAhead(ui));
}

// 再生バーは状態表示・スライダー位置だけ毎回同期し、DOMは初回に一度だけ作る。
function updateReplayBar(ui, data) {
  const slot = $('#replay-slot');
  if (!slot) return;
  if (!REPLAYABLE_STATUS.includes(data.status)) {
    slot.innerHTML = '';
    ui.replayBarKey = '';
    return;
  }
  if (!ui.replayBarKey) {
    ui.replayBarKey = 'bar';
    slot.innerHTML = `<div class="replay-bar paper" aria-label="対戦記録の再生">
      <button class="btn btn--small" data-action="reveal"></button>
      <select aria-label="場面ジャンプ" id="jump"></select>
      <div class="replay-status"><span class="replay-dot" aria-hidden="true"></span><span id="replay-label"></span></div>
      <input type="range" id="replay-range" min="0" max="${ui.total}" value="0" step="1" aria-label="再生位置">
      <div class="replay-controls">
        <button class="btn btn--small" type="button" data-action="replay-toggle">▶ 再生</button>
        <button class="btn btn--small" type="button" data-action="replay-restart">⏮ 最初から</button>
        <button class="btn btn--small" type="button" data-action="replay-end">⏭ 最後へ</button>
        <label class="replay-speed">速度 <select id="replay-speed" aria-label="再生速度">
          <option value="0.5">0.5×</option><option value="1" selected>1×</option><option value="2">2×</option><option value="4">4×</option>
        </select></label>
      </div></div>`;
    $('#jump').onchange = e => {
      if (e.target.value) replaySeek(ui, Number(e.target.value));
      e.target.value = '';
    };
    slot.querySelector('#replay-range').addEventListener('input', e => replaySeek(ui, Number(e.target.value)));
    slot.querySelector('#replay-speed').addEventListener('change', e => { ui.replay.speed = Number(e.target.value) || 1; });
  }
  const sceneKey = `${ui.god}:${ui.total}`;
  if (ui.sceneKey !== sceneKey) {
    ui.sceneKey = sceneKey;
    $('#jump').innerHTML = '<option value="">場面ジャンプ</option>' + scenes(ui.timeline).map(([label,pos]) => `<option value="${pos}">${escapeHtml(label)}</option>`).join('');
  }
  $('[data-action="reveal"]').textContent = ui.god ? '推理に戻る' : '★ 神視点に変更（ネタバレ）';
  const label = $('#replay-label');
  const range = $('#replay-range');
  const toggle = slot.querySelector('[data-action="replay-toggle"]');
  const speed = $('#replay-speed');
  if (range) {
    range.max = ui.total;
    if (document.activeElement !== range) range.value = ui.pos;
  }
  const done = ui.pos >= ui.total;
  const playing = ui.replay.playing;
  if (label) {
    label.textContent = ui.mode === 'live' && !done
      ? `対戦記録を再生しています ${ui.pos}/${ui.total}`
      : done ? `再生完了 ${ui.total}/${ui.total}` : `対戦記録 ${ui.pos}/${ui.total}`;
  }
  slot.classList.toggle('is-playing', playing);
  slot.classList.toggle('is-done', done);
  if (toggle) toggle.textContent = playing ? '⏸ 一時停止' : done ? '↻ もう一度' : ui.pos > 0 ? '▶ 再開' : '▶ 再生';
  if (speed && document.activeElement !== speed) speed.value = String(ui.replay.speed);
}

function speechButtons(e) {
  if (matchUI.mode !== 'live') return '';
  const button = (action,label) => `<button class="btn btn--small" data-action="${action}" data-seq="${Number(e.seq)}">${label}</button>`;
  return button('pin','ここで読む') + (matchUI.viewRoom.viewer.can_consult ? button('quote','引用して助言') : '');
}

function renderCurrentSpeech() {
  const ui = matchUI;
  const events = ui.viewEvents || state.events;
  const hasWhisper = events.some(e => e.type === 'whisper');
  if (!hasWhisper) ui.channel = 'talk';
  const pinned = events.find(e => e.seq === ui.pin);
  const latest = pinned || events.findLast(e => e.type === ui.channel);
  const count = pinned ? newerCount(events,pinned) : 0;
  const speaker = latest && ui.viewRoom.seats.find(s => s.agent_idx === latest.from_idx);
  const key = JSON.stringify([latest, speaker?.avatar_url, ui.channel, hasWhisper, ui.pin, count, ui.mode, ui.viewRoom.viewer.can_consult]);
  if (key === ui.speechKey) return;
  const isNew = ui.speechKey !== '';
  ui.speechKey = key;
  const focus = document.activeElement?.dataset.action;
  $('#current-speech').innerHTML = `<section class="paper current-speech ${ui.channel === 'whisper' ? 'event-whisper' : ''}" aria-label="最新の発言"><div class="speech-heading">${speaker ? avatarHtml(speaker, latest.expression || 'neutral') : ''}<span class="speech-number">${latest ? String(latest.from_idx).padStart(2, '0') : '…'}</span><div><span class="speech-eyebrow">${pinned ? '固定中 · 卓と試合は進行します' : ui.channel === 'whisper' ? '🐺 人狼の囁き' : 'LATEST TALK · 最新の公開発言'}</span><h2>${latest ? escapeHtml(seatNameOf(latest.from_idx)) : '最初の発言を待っています'}</h2></div></div><p class="speech-text">${escapeHtml(latest ? displayTalkText(latest.text) : 'AIたちの会話が始まると、ここに届きます。')}</p><div class="speech-actions"><span class="field-hint">${latest ? `${latest.day}日目` : '発言・投票はAIが行います'}</span><div class="steps">${pinned ? `<button class="btn btn--primary" data-action="latest">最新へ ${count} 件</button>` : latest ? speechButtons(latest) : ''}${hasWhisper ? `<button class="btn btn--small" data-action="channel">${ui.channel === 'talk' ? '人狼の囁きへ' : '公開会話へ'}</button> ` : ''}${latest ? `<button class="btn btn--small" data-action="full-speech" data-seq="${Number(latest.seq)}">全文を読む ↗</button>` : ''}</div></div></section>`;
  if (focus) [...$('#current-speech').querySelectorAll('[data-action]')].find(el => el.dataset.action === focus)?.focus({ preventScroll: true });
  $('#current-speech .current-speech')?.classList.toggle('is-new', isNew);
}

function updateOwnerPanel(data) {
  const ui = matchUI;
  const mine = data.seats.find(s => s.is_mine);
  const key = JSON.stringify([data.viewer, data.private_agent, data.status, mine?.avatar_url, mine?.expression, mine?.connected, mine?.substitute, mine?.alive, mine?.rental_state, mine?.rental_error, mine?.rental_name, mine?.rental_skill]);
  if (key !== ui.ownerKey && !(state.composingField && $('#owner-panel').contains(state.composingField))) {
    const panel = $('#owner-panel');
    const values = Object.fromEntries([...panel.querySelectorAll('input[name], textarea[name]')].map(field => [field.name, field.value]));
    const detailsOpen = panel.querySelector('.rental-edit')?.open;
    const focused = panel.contains(document.activeElement) ? document.activeElement.name : '';
    const selection = focused ? [document.activeElement.selectionStart, document.activeElement.selectionEnd] : null;
    panel.innerHTML = rightPanelHtml(data);
    for (const field of panel.querySelectorAll('input, textarea')) {
      if (field.name && Object.prototype.hasOwnProperty.call(values, field.name)) field.value = values[field.name];
    }
    if (panel.querySelector('.rental-edit')) panel.querySelector('.rental-edit').open = detailsOpen;
    bindOwner(data);
    if (focused) {
      const field = [...panel.querySelectorAll('input, textarea')].find(el => el.name === focused);
      field?.focus({ preventScroll: true });
      if (field && selection) field.setSelectionRange(...selection);
    }
    ui.ownerKey = key;
  }
  const log = $('#consult-log');
  if (log) {
    const notes = (ui.mode === 'live' ? state.events : ui.viewEvents).filter(e => ['owner_advice', 'owner_note'].includes(e.type));
    const badge = $('.owner-open');
    const last = notes.findLast(e => e.type === 'owner_note')?.seq || 0;
    if (ui.panel === 'owner' || badge && !badge.offsetWidth) ui.read = last;
    const unread = notes.filter(e => e.type === 'owner_note' && e.seq > (ui.read || 0)).length;
    if (badge) badge.textContent = unread ? '自分のAI ● ' + unread : '自分のAI';
    const key = JSON.stringify([notes,data.private_agent?.advice]);
    if (log.dataset.events !== key) {
      const follow = log.scrollHeight - log.scrollTop - log.clientHeight < 40;
      const top = log.scrollTop;
      let accepted = 0;
      log.innerHTML = notes.map(e => {
        const status = e.type === 'owner_advice' ? receipt(++accepted, data.private_agent?.advice) : '';
        return eventHtml(e) + (status ? `<small>${status}</small>` : '');
      }).join('') || '<p class="field-hint">AIとの個別メッセージが届きます。</p>';
      log.dataset.events = key;
      log.scrollTop = follow ? log.scrollHeight : top;
    }
  }
}

function openGameSheet(title, panel, trigger) {
  const ui = matchUI;
  if (ui.sheet.open) ui.sheet.close();
  ui.panel = panel;
  ui.menuKey = '';
  ui.trigger = trigger;
  $('#game-sheet-title', ui.sheet).textContent = title;
  $('.sheet-body', ui.sheet).replaceChildren();
}

function handleMatchClick(e) {
  const button = e.target.closest('button');
  if (!button || !matchUI) return;
  const action = button.dataset.action;
  const ui = matchUI;
  if (button.dataset.view) {
    button.disabled = true;
    state.switchView(button.dataset.view).catch(error => toast(error.message)).finally(() => button.disabled = false);
  } else if (action === 'choose') chooseReplay(state.room);
  else if (action === 'reveal') {
    ui.god = !ui.god;
    ui.pin = null;
    ui.channel = 'talk';
    clearTimeout(ui.replayTimer);
    ui.replayTimer = null;
    renderMatch(state.room);
    scheduleReplay(ui);
  } else if (action === 'pin' || action === 'quote') {
    const speech = ui.viewEvents.find(e => e.seq === Number(button.dataset.seq));
    if (!speech) return;
    if (action === 'pin') {
      ui.pin = speech.seq;
      ui.channel = speech.type;
      renderCurrentSpeech();
      $('[data-action="latest"]').focus();
    } else {
      const field = $('#consult-form textarea');
      if (!field) return;
      if (!field.offsetWidth) $('.owner-open').click();
      const draft = `${seatNameOf(speech.from_idx)}「${[...speech.text].slice(0,48).join('')}」について質問して。`;
      field.value = [field.value,draft].filter(Boolean).join('\n');
      field.focus();
    }
  } else if (action === 'latest') {
    ui.pin = null;
    renderCurrentSpeech();
    $('#current-speech [data-action="pin"]')?.focus();
  } else if (button.dataset.seatId) {
    openGameSheet('参加者', 'seat', button);
    matchUI.seatId = button.dataset.seatId;
    renderSeatDetail(matchUI.seatId);
    matchUI.sheet.showModal();
  } else if (action === 'history' || action === 'full-speech') matchUI.history.open(button, action === 'full-speech' ? Number(button.dataset.seq) : null);
  else if (action === 'owner') {
    matchUI.read = matchUI.viewEvents.at(-1)?.seq || 0;
    button.textContent = '自分のAI';
    openGameSheet('自分のAI', 'owner', button);
    $('.sheet-body', matchUI.sheet).append($('#owner-panel'));
    matchUI.sheet.showModal();
  } else if (action === 'menu') {
    openGameSheet('ルーム', 'menu', button);
    renderRoomMenu();
    matchUI.sheet.showModal();
  } else if (action === 'channel') {
    matchUI.pin = null;
    matchUI.channel = matchUI.channel === 'talk' ? 'whisper' : 'talk';
    renderCurrentSpeech();
  } else if (action === 'replay-toggle') {
    if (matchUI.replay.playing) replayPause(matchUI); else replayPlay(matchUI);
  } else if (action === 'replay-restart') {
    replaySeek(matchUI, 0, { autoplay: true });
  } else if (action === 'replay-end') {
    replaySeek(matchUI, matchUI.total);
  }
}

function renderSeatDetail(id) {
  const seat = (matchUI?.viewRoom?.seats || state.room.seats).find(s => s.seat_id === id);
  if (!seat) return;
  $('.sheet-body', matchUI.sheet).innerHTML = `<div class="paper panel seat-detail">${avatarHtml(seat)}<span class="speech-number">${String(seat.agent_idx).padStart(2, '0')}</span><h3>${escapeHtml(seatNameOf(seat.agent_idx))}</h3><p>${seat.is_mine ? 'あなたのAI · ' : ''}${seat.alive ? '生存' : '死亡'}</p><p>参加者：${escapeHtml(seat.user_name || '—')}</p><p>チーム：${escapeHtml(seat.team_name || '—')}</p><span class="own-role">${escapeHtml(roleLabel(seat.role))}</span></div>`;
}

function renderRoomMenu() {
  const data = matchUI?.viewRoom || state.room;
  const key = JSON.stringify([data.name, data.seats, data.roles, data.connected]);
  if (matchUI.menuKey === key) return;
  matchUI.menuKey = key;
  const body = $('.sheet-body', matchUI.sheet);
  const focus = document.activeElement?.dataset.action;
  const expanded = body.querySelector('details')?.open;
  body.innerHTML = `<p><strong>${escapeHtml(data.name)}</strong></p><p class="field-hint">RoomID <code>${escapeHtml(data.room_id)}</code></p><button class="btn" data-action="share">観戦URLをコピー</button><div style="margin-top:20px">${seatListHtml(data)}</div><p><a class="btn" href="#/">トップへ戻る</a></p>`;
  if (expanded) body.querySelector('details').open = true;
  const share = $('[data-action="share"]', body);
  share.onclick = () => shareUrl(roomUrl(data.room_id), { clipboard: navigator.clipboard, notify: toast, ask: (m,v) => window.prompt(m,v), label: '観戦URL' });
  if (focus === 'share') share.focus({ preventScroll: true });
}
