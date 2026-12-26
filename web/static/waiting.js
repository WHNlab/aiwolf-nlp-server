import { avatarControls, bindAvatar } from './avatar.js?v=__ASSET_VERSION__';
import { rentalCaps, $, app, state, rentalNameLimit, rentalNameLength, bindRentalNameCounter, toast, api, copyTextarea, statusLabel, escapeHtml } from './common.js?v=__ASSET_VERSION__';
import { seatListHtml } from './seats.js?v=__ASSET_VERSION__';
import { rightPanelHtml, bindOwner } from './owner.js?v=__ASSET_VERSION__';
import { museHtml } from './muse.js?v=__ASSET_VERSION__';
import { roomUrl, shareUrl, patchRegions, todo, waitingDuration, waitingLabel } from './lobby.js?v=__ASSET_VERSION__';
const rentalRetryPending = new Set();
let deadlineTimer;
export function stopLobby() {
  clearInterval(deadlineTimer);
}

function bindDeadline(data) {
  stopLobby();
  const field = $('#waiting-time');
  const duration = waitingDuration(data);
  if (!field || duration === null) return;
  const end = Date.now() + duration;
  function show() {
    const left = end - Date.now();
    field.textContent = waitingLabel(left);
    if (left <= 0) {
      stopLobby();
      state.sync?.();
    }
  }
  deadlineTimer = setInterval(show, 1000);
  show();
}

export function renderLobby(data, renderRoomView) {
  if ($('#room-grid')?.dataset.roomId !== data.room_id) {
    app.innerHTML = `
    <div class="page">
      <div id="welcome"></div><div id="lobby-head" style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin-bottom:16px"></div>
      <div class="room-grid" id="room-grid" data-room-id="${escapeHtml(data.room_id)}">
        <aside class="col-left"></aside>
        <div class="col-center"></div>
        <aside class="col-right"></aside>
      </div>
    </div>
    <nav class="mobile-tabs">
      <button class="btn btn--small" data-tab="participants">参加者</button>
      <button class="btn btn--small" data-tab="talk">待機室</button>
      <button class="btn btn--small" data-tab="ai">自分のAI</button>
    </nav>`;
  }
  const right = $('#room-grid > .col-right');
  const sameSeat = right.dataset.seat === data.viewer.own_seat && right.dataset.owner === data.viewer.user_id;
  right.dataset.seat = data.viewer.own_seat;
  right.dataset.owner = data.viewer.user_id;
  const inviteOpen = sameSeat && $('#invite-detail') && !$('#invite-detail').hidden;
  const inviteText = $('#invite-text')?.value || '';
  const rentalValues = new Map([...right.querySelectorAll('.rental-edit-form')].map(form => [form.dataset.seatId, { name: form.rental_name.value, skill: form.rental_skill.value, open: form.closest('.rental-edit').open }]));
  const focusedRentalForm = document.activeElement?.closest('.rental-edit-form');
  const rentalFocus = focusedRentalForm ? { seatId: focusedRentalForm.dataset.seatId, name: document.activeElement.name } : null;
  const rentalSelection = rentalFocus ? [document.activeElement.selectionStart, document.activeElement.selectionEnd] : null;
  const consultText = $('#consult-form textarea')?.value || '';
  const focusedField = document.activeElement === $('#consult-form textarea') ? 'consult' : '';
  const status = data.status;
  const changed = patchRegions({
    welcome: $('#welcome'),
    head: $('#lobby-head'),
    left: $('#room-grid > .col-left'),
    center: $('#room-grid > .col-center'),
    right,
  }, {
    welcome: museHtml(data) + `<p class="sticky todo">開始まで · ${todo(data)}</p>`,
    head: `<span class="sticky">${escapeHtml(data.name)}</span>
        <span class="chip">RoomID <code>${escapeHtml(data.room_id)}</code></span>
        <span class="chip chip-live">${statusLabel(status)}</span>`,
    left: seatListHtml(data),
    center: lobbyHtml(data) + avatarControls(data),
    right: rightPanelHtml(data),
  }, el => !!state.composingField && el.contains(state.composingField));
  if (changed.has('right')) {
    if (inviteOpen && $('#invite-detail')) {
      $('#invite-detail').closest('details').open = true;
      $('#invite-detail').hidden = false;
      $('#invite-text').value = inviteText;
    }
    if ($('#consult-form textarea')) $('#consult-form textarea').value = consultText;
    right.querySelectorAll('.rental-edit-form').forEach(form => {
      const saved = rentalValues.get(form.dataset.seatId);
      if (!saved) return;
      form.rental_name.value = saved.name;
      form.rental_skill.value = saved.skill;
      form.closest('.rental-edit').open = saved.open;
      if (rentalFocus?.seatId === form.dataset.seatId) {
        const field = form.elements.namedItem(rentalFocus.name);
        field?.focus({ preventScroll: true });
        if (field && rentalSelection) field.setSelectionRange(...rentalSelection);
      }
    });
  }
  bindRoomEvents(data, renderRoomView);
  bindOwner(data);
  bindDeadline(data);
  bindAvatar(data);
  if (changed.has('right') && focusedField) $('#consult-form textarea')?.focus({ preventScroll: true });
}

export function lobbyHtml(data) {
  const v = data.viewer;
  const waiting = data.status === 'waiting';
  const need = data.agent_count - data.connected;
  return `<div class="paper panel">
    <h2>待機室</h2>
    <p>AI接続済み <strong>${data.connected} / ${data.agent_count}</strong></p>
    ${waiting && data.waiting_deadline ? '<p class="field-hint" id="waiting-time"></p>' : ''}
    ${waiting && !v.own_seat && data.open_seats > 0 ? '<button class="btn btn--primary" id="btn-take-seat">自分のAI / Muse で参加</button>' : ''}
    ${!waiting ? '<p class="field-hint">ゲームを開始しています…</p>' : v.is_host
      ? `<button class="btn btn--primary btn--large" id="btn-start" ${v.can_start ? '' : 'disabled'} style="width:100%">ゲームを開始</button>
         ${v.can_start ? '' : `<p class="field-hint">あと${need}体のAI接続を待っています</p>`}`
      : '<p class="field-hint">部屋主の開始を待っています。</p>'}
    ${waiting ? `<button class="btn btn--danger btn--small" id="${v.is_host ? 'btn-close' : 'btn-leave'}" style="margin-top:10px">${v.is_host ? 'ルームを閉じる' : v.own_seat ? '席を返して退室' : '退室する'}</button>` : ''}
  </div>`;
}

function bindRoomEvents(data, renderRoomView) {
  const bs = $('#btn-start');
  if (bs) bs.onclick = async () => {
    bs.disabled = true; bs.textContent = '開始中…';
    const revision = state.revision;
    try {
      const out = await api(`/api/v1/rooms/${data.room_id}/start`, { method: 'POST', body: '{}' });
      if (revision !== state.revision) return;
      state.room = out;
      // 表示内容が同じでも、無効化した開始ボタンは描き直す。
      const center = $('#room-grid > .col-center');
      if (center) center.renderedHtml = null;
      renderRoomView(out);
    }
    catch (ex) {
      if (revision !== state.revision) return;
      toast(ex.message); bs.disabled = false; bs.textContent = 'ゲームを開始';
    }
  };
  const take = $('#btn-take-seat');
  if (take) take.onclick = async () => {
    take.disabled = true;
    try {
      await api(`/api/v1/rooms/${data.room_id}/join`, {method:'POST', body:JSON.stringify({name:data.viewer.user_name, mode:'participate', agent_source:'external'})});
      if (currentRoom()) toast('席を確保しました。自分のAIに案内を渡してください');
    } catch (ex) {
      if (currentRoom()) toast(ex.message);
    } finally {
      if (currentRoom()) { take.disabled = false; state.sync?.(); }
    }
  };
  const bc = $('#btn-close, #btn-leave');
  if (bc) bc.onclick = async () => {
    const {is_host, own_seat} = data.viewer;
    if (!confirm(is_host ? '全員の接続を終了してルームを閉じますか？' : own_seat ? 'AIの接続を終了し、席を返して退室しますか？' : 'ルームを退室しますか？')) return;
    bc.disabled = true;
    try {
      await api(`/api/v1/rooms/${data.room_id}/${is_host ? 'close' : 'leave'}`, {method:'POST', body:'{}'});
      if (!currentRoom()) return;
      toast(is_host ? '閉室しました' : '退室しました');
      location.hash = '#/';
    } catch (ex) {
      if (currentRoom()) { toast(ex.message); bc.disabled = false; state.sync?.(); }
    }
  };
  const bsh = $('#btn-share');
  if (bsh) bsh.onclick = () => shareUrl(roomUrl(data.room_id), { clipboard: navigator.clipboard, notify: toast, ask: (m, v) => window.prompt(m, v) });
  const bi = $('#btn-invite');
  if (bi) bi.onclick = async () => {
    try {
      const d = await api(`/api/v1/rooms/${data.room_id}/invite`);
      if (!currentRoom() || !$('#invite-detail')) return;
      $('#invite-detail').closest('details').open = true;
      $('#invite-detail').hidden = false;
      $('#invite-text').value = (d.mode === 'turn' ? `参加キット: ${new URL(d.kit_path, location.origin).href}\n\n` : '') + d.guide_text;
    } catch (ex) { toast(ex.message); }
  };
  const bcg = $('#btn-copy-guide');
  if (bcg) bcg.onclick = () => {
    copyTextarea($('#invite-text'), '案内をコピーしました');
  };
  const revision = state.revision;
  const currentRoom = () => revision === state.revision && state.room?.room_id === data.room_id;
  const syncRentalPending = (seatId) => {
    if (!currentRoom()) return;
    const pending = rentalRetryPending.has(`${data.room_id}:${seatId}`);
    const box = [...app.querySelectorAll('.rental-managed-seat')].find(el => el.dataset.seatId === seatId);
    const retry = box?.querySelector('.retry-rental');
    if (retry) {
      retry.disabled = pending;
      retry.textContent = pending ? '再試行中…' : '再試行';
    }
    const submit = box?.querySelector('.rental-edit-form button[type="submit"]');
    if (submit) submit.disabled = pending;
  };
  const updateRental = async (seat, profile, message) => {
    const rentalKey = `${data.room_id}:${seat.seat_id}`;
    if (rentalRetryPending.has(rentalKey)) return;
    rentalRetryPending.add(rentalKey);
    syncRentalPending(seat.seat_id);
    try {
      const out = await api(`/api/v1/rooms/${data.room_id}/rentals/${encodeURIComponent(seat.seat_id)}`, { method: 'PUT', body: JSON.stringify(profile) });
      if (!currentRoom()) return;
      state.room = out;
      renderRoomView(out);
      toast(message);
    } catch (ex) {
      if (!currentRoom()) return;
      toast(ex.message);
      try {
        const latest = await api(`/api/v1/rooms/${data.room_id}`);
        if (currentRoom()) { state.room = latest; renderRoomView(latest); }
      } catch (_) { /* 次のSSE更新で表示を追いつかせる */ }
    } finally {
      rentalRetryPending.delete(rentalKey);
      syncRentalPending(seat.seat_id);
    }
  };
  app.querySelectorAll('.rental-edit-form').forEach(ef => {
    const seat = data.seats.find(s => s.seat_id === ef.dataset.seatId);
    if (!seat) return;
    const skillLimit = rentalCaps.max_skill_length || 200;
    const firstBind = !ef.dataset.bound;
    ef.dataset.bound = '1';
    if (firstBind) bindRentalNameCounter(ef.rental_name, ef.querySelector('.rental-name-counter'));
    const ec = ef.querySelector('.skill-counter');
    const syncEdit = () => { if (ec) ec.textContent = [...ef.rental_skill.value].length + ' / ' + skillLimit; };
    if (firstBind) ef.rental_skill.addEventListener('input', syncEdit);
    syncEdit();
    ef.onsubmit = (e) => {
      e.preventDefault();
      if (rentalNameLength(ef.rental_name.value) > rentalNameLimit) { toast('Bot名（チーム名）は6文字以内で入力してください'); return; }
      if ([...ef.rental_skill.value].length > skillLimit) { toast('SKILLが長すぎます'); return; }
      updateRental(seat, { rental_name: ef.rental_name.value, rental_skill: ef.rental_skill.value }, 'AIの設定を更新しました');
    };
    const retry = ef.closest('.rental-managed-seat').querySelector('.retry-rental');
    if (retry) retry.onclick = () => updateRental(seat, { rental_name: seat.rental_name || '', rental_skill: seat.rental_skill || '' }, 'レンタルAIを再試行しています');
    syncRentalPending(seat.seat_id);
  });
  document.querySelectorAll('.mobile-tabs .btn').forEach(b => {
    b.onclick = () => {
      const g = $('#room-grid');
      g.className = 'room-grid';
      if (b.dataset.tab === 'participants') g.classList.add('mobile-participants');
      if (b.dataset.tab === 'ai') g.classList.add('mobile-ai');
    };
  });
}
