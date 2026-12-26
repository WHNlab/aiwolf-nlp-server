import { avatarHtml } from './avatar.js?v=__ASSET_VERSION__';
import { seatStatus } from "./lobby.js?v=__ASSET_VERSION__";
import { $, roleLabel, escapeHtml } from './common.js?v=__ASSET_VERSION__';
export function seatListHtml(data) {
  const rows = data.seats.map(s => {
    const cls = ['seat-row'];
    if (!s.user_name && !s.team_name) cls.push('empty');
    if (s.connected) cls.push('connected');
    if (s.alive === false && data.status === "running") cls.push('dead');
    const isRental = s.source === 'rental';
    const name = isRental ? (s.rental_name || 'レンタルAI') : (s.connected ? (s.team_name || s.user_name || 'AI') : (s.user_name || '空席'));
    let sub = s.is_mine ? 'あなた' : (s.game_name || s.team_name || '');
    if (isRental) {
      const st = { preparing: 'AIの応答を確認中…', ready: '準備できました', playing: '参戦中', degraded: '代替行動中', finished: '終了', failed: '準備に失敗' }[s.rental_state] || s.rental_state || '状態確認中';
      sub = 'レンタルAI · ' + st + (s.is_mine ? '（あなたのAI）' : s.is_managed ? '（作成したAI）' : '');
      if (!s.is_mine && s.user_name) sub = s.user_name + ' · ' + sub;
      if (s.is_mine && s.rental_error) sub += ' — ' + s.rental_error;
    } else if (s.connected && s.user_name) {
      sub = s.is_mine ? `あなた · ${s.user_name}` : `所有者: ${s.user_name}`;
    }
    return `<li class="${cls.join(' ')}">
      ${["waiting","starting"].includes(data.status) ? `<b class="seat-state">${seatStatus(s)}</b>` : ""}
      ${s.user_name || s.team_name ? avatarHtml(s) : ''}<span class="seat-name">${escapeHtml(name)}</span>
      <span class="seat-sub">${escapeHtml(sub)}</span>
      <span class="seat-role ${s.is_mine ? 'mine' : ''}">${escapeHtml(roleLabel(s.role))}</span>
    </li>`;
  }).join('');
  return `<div class="paper panel"><h3>参加者 ${data.connected} / ${data.agent_count}</h3>
    <ul class="seat-list">${rows}</ul>
    <details style="margin-top:12px"><summary class="field-hint" style="cursor:pointer;font-weight:700">役職構成</summary>
    <p class="field-hint">${Object.entries(data.roles || {}).filter(([, n]) => n > 0).map(([k, n]) => `${escapeHtml(roleLabel(k))}×${n}`).join(' / ')}</p></details>
  </div>`;
}
