import { avatarControls, bindAvatar } from './avatar.js?v=__ASSET_VERSION__';
import { $, state, rentalNameLength, toast, api, roleLabel, escapeHtml } from './common.js?v=__ASSET_VERSION__';
import { resultLabel } from './lobby.js?v=__ASSET_VERSION__';
import { museHtml, bindMuse } from './muse.js?v=__ASSET_VERSION__';
import { play } from './sound.js?v=__ASSET_VERSION__';
export function rightPanelHtml(data) {
  const v = data.viewer;
  const p = data.private_agent;
  const mine = data.seats.find(s => s.is_mine);
  const myRental = mine?.source === 'rental' && mine;
  let html = '';
  if (mine?.substitute && !data.replaying) {
    html += `<section class="paper panel handoff" role="status"><h3>${mine.substitute === 'rental' ? 'レンタルAI' : '自動代打'}に交代しました</h3>
      <p class="field-hint">同じ役職で試合を続けます。自分のAIの再接続・助言はできません。この試合は勝率の集計から外れます。</p></section>`;
  }
  if (myRental?.rental_error && !['waiting', 'starting'].includes(data.status)) {
    html += `<div class="paper panel rental-error"><h3>レンタルAIの状態</h3><p class="field-hint">${escapeHtml(myRental.rental_error)}</p></div>`;
  }
  if (p) {
    const k = p.knowledge || {};
    let know = `<span class="owner-eyebrow">YOUR AGENT</span><span class="own-role">${escapeHtml(roleLabel(p.role))}</span><p class="field-hint">${p.alive ? 'あなたのAIは生存しています' : 'あなたのAIは死亡しました。'}</p>`;
    if (k.allies && k.allies.length) {
      know += `<p class="field-hint">人狼の仲間: ${k.allies.map(escapeHtml).join('、')}</p>`;
    }
    if (k.divine_results && k.divine_results.length) {
      know += '<p class="field-hint">占い結果:</p>' + k.divine_results.map(r =>
        `<div class="paper-inset" style="padding:6px 10px;margin-bottom:4px;font-size:0.85rem">${r.day}日目 ${escapeHtml(r.target || '?')} → ${escapeHtml(resultLabel(r.result))}</div>`).join('');
    }
    if (k.medium_results && k.medium_results.length) {
      know += '<p class="field-hint">霊媒結果:</p>' + k.medium_results.map(r =>
        `<div class="paper-inset" style="padding:6px 10px;margin-bottom:4px;font-size:0.85rem">${r.day}日目 ${escapeHtml(r.target || '?')} → ${escapeHtml(resultLabel(r.result))}</div>`).join('');
    }
    if (p.god_roles?.length) know += `<section class="gold"><h4>★ 神視点・全役職</h4>${p.god_roles.map(s => escapeHtml(s.name) + ' · ' + escapeHtml(roleLabel(s.role))).join('<br>')}</section>`;
    html += `<div class="paper panel personal"><h3>◆ 自分のAI</h3>${know}</div>`;
  }
  if (p || v.can_consult) {
    html += `<div class="paper panel">
      <h3>◆ 相棒ノート</h3>
      <p class="field-hint">あなたのAIにだけ届きます。ゲームの発言・投票はAIが行います。</p>
      <div class="consult-log" id="consult-log"></div>
      ${v.can_consult ? `<form id="consult-form" style="margin-top:10px">
        <textarea name="text" rows="3" maxlength="1000" placeholder="助言を書く…" aria-label="自分のAIへの助言"></textarea>
        <button class="btn btn--small btn--primary" type="submit" style="margin-top:6px">AIに送る</button>
        <p class="field-hint">受付 ${Number(p?.advice?.sent || 0)} 件 · 残り ${Number(p?.advice?.remaining ?? 0)} 件</p>
      </form>` : '<p class="field-hint">現在は助言を送信できません。</p>'}
    </div>`;
  }
  if (data.status === 'waiting' || data.status === 'starting') {
    html += `<div class="paper panel public-link"><h3>🔗 友達に渡すURL</h3><p>${data.is_public ? '公開ルームの招待リンクです。' : '非公開ルームです。招待する人だけに共有してください。'}</p><button class="btn" id="btn-share">招待URLをコピー</button></div>` + inviteHtml(data);
  }
  if (data.status === 'running' && !data.replaying) {
    html += avatarControls(data) + museHtml(data);
    if (mine?.alive && !mine.substitute && !myRental) {
      html += `<section class="paper panel handoff"><h3>途中で抜けるとき</h3>
        <p class="field-hint">観戦画面を閉じても AI は接続を続けます。操作を代打に任せると、この試合は勝率に含まれません。</p>
        <button class="btn btn--small" type="button" id="handoff">代打に任せて退出</button></section>`;
    }
  }
  return html || `<div class="paper panel"><span class="owner-eyebrow">SPECTATOR</span><h3>${data.viewer.view_mode === 'omniscient' ? '神視点で観戦中' : '公開視点で観戦中'}</h3><p class="field-hint">席を選ぶと参加者の詳細、履歴からこれまでの会話を確認できます。</p></div>`;
}

function inviteHtml(data) {
  const mySeat = data.seats.find(s => s.is_mine);
  if (mySeat && mySeat.source === 'rental') {
    const managedSeats = data.seats.filter(s => s.source === 'rental' && (s.is_mine || s.is_managed)).sort((a, b) => Number(b.is_mine) - Number(a.is_mine));
    return `<div class="paper panel invite-box">
    <h3>レンタルAI · ${managedSeats.length}体</h3>
    <p class="field-hint">${managedSeats.length > 1 ? '最初のAIの視点だけが開きます。追加したAIの役職・個別メッセージは見えません。' : '準備が完了すると参加できます。'}</p>
    ${managedSeats.map((seat, index) => {
      const stLabel = { preparing: 'AIの応答を確認中…', ready: '準備できました', playing: '参戦中', degraded: '代替行動中', finished: '終了', failed: '準備に失敗' }[seat.rental_state] || seat.rental_state || '状態確認中';
      return `<div class="rental-managed-seat" data-seat-id="${escapeHtml(seat.seat_id)}">
        <strong>${index + 1}. ${escapeHtml(seat.rental_name || 'レンタルAI')}${seat.is_mine ? ' · あなたの視点' : ''}</strong>
        <p class="field-hint">${escapeHtml(stLabel)}${seat.rental_error ? '（' + escapeHtml(seat.rental_error) + '）' : ''}</p>
        ${seat.rental_state === 'failed' ? '<p class="field-hint">原因を解消後、60秒ほど待って再試行してください。</p><button class="btn btn--small retry-rental" type="button">再試行</button>' : ''}
        <details class="rental-edit"><summary class="field-hint" style="cursor:pointer;font-weight:700">AIの設定を変更</summary>
          <form class="rental-edit-form" data-seat-id="${escapeHtml(seat.seat_id)}" style="margin-top:8px">
            <label class="field"><span class="field-label">Bot名（チーム名・6文字以内）</span>
              <input type="text" name="rental_name" value="${escapeHtml(seat.rental_name || '')}">
              <small class="field-hint rental-name-counter">${rentalNameLength(seat.rental_name || '')} / 6</small>
            </label>
            <div class="field"><span class="field-label">カスタムSKILL</span>
              <textarea name="rental_skill" rows="3" maxlength="200">${escapeHtml(seat.rental_skill || '')}</textarea>
              <div class="skill-footer"><span></span><span class="skill-counter">0 / 200</span></div>
            </div>
            <button class="btn btn--small" type="submit">保存して再接続</button>
          </form>
        </details>
      </div>`;
    }).join('')}

  </div>`;
  }
  if (!mySeat) return '';
  return `<details class="paper panel secret"><summary>🔒 参加キット（CLI）・秘密</summary>
    <button class="btn" id="btn-invite">自分のAI用の案内を表示</button>
    <div id="invite-detail" hidden style="margin-top:10px">
      <textarea id="invite-text" rows="8" readonly></textarea>
      <button class="btn btn--small" id="btn-copy-guide" style="margin-top:6px">案内をコピー</button>
      <p class="field-hint">案内をAIに渡すと、接続と参加の手順を確認できます。招待設定は自分のAIだけに渡してください。参加キット初版はターン制専用です。</p>
    </div>
  </details>`;
}

export function bindOwner(data) {
  bindMuse(data);
  if (data.status === 'running') bindAvatar(data);
  const handoff = $('#handoff');
  if (handoff) handoff.onclick = async () => {
    if (!window.confirm('この試合の操作を代打に任せて退出しますか？ 自分のAIには戻せません。写真は削除され、試合は続きます。')) return;
    handoff.disabled = true;
    try {
      await api(`/api/v1/rooms/${data.room_id}/leave`, {method:'POST',body:'{}'});
      if (state.room?.room_id !== data.room_id) return;
      location.hash = '#/';
      toast('代打に任せて退出しました');
    } catch (e) { toast(e.message); handoff.disabled = false; }
  };
  const cf = $('#consult-form');
  if (cf && state.pendingAdvice) {
    $('button', cf).disabled = true;
    $('button', cf).textContent = '送信中…';
  }
  if (cf) cf.onsubmit = async (e) => {
    e.preventDefault();
    const t = cf.text.value.trim();
    if (!t || state.pendingAdvice) return;
    const pending = state.pendingAdvice = {room:data.room_id};
    const submit = $('button', cf);
    submit.disabled = true;
    submit.textContent = '送信中…';
    try {
      await api(`/api/v1/rooms/${data.room_id}/consultations`, { method: 'POST', body: JSON.stringify({ text: t }) });
      if (state.pendingAdvice !== pending) return;
      const currentField = $('#consult-form textarea');
      if (state.room?.room_id === data.room_id && currentField?.value.trim() === t) currentField.value = '';
      toast('助言を受け付けました');
      play('advice');
      state.sync?.();
    } catch (ex) { toast(ex.message); }
    finally {
      if (state.pendingAdvice === pending) {
        state.pendingAdvice = null;
        const button = $('#consult-form button');
        if (button) { button.disabled = false; button.textContent = 'AIに送る'; }
      }
    }
  };
}
