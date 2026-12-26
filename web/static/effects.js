import { statsLabel } from './profile.js?v=__ASSET_VERSION__';
import { escapeHtml, roleLabel } from './common.js?v=__ASSET_VERSION__';
import { teamLabel } from './lobby.js?v=__ASSET_VERSION__';
import { outcome } from './replay.js?v=__ASSET_VERSION__';

export function notice(e, name) {
  const target = e.to_idx && !e.guarded ? escapeHtml(name(e.to_idx)) : '';
  const night = e.type === 'attack';
  const message = night ? (target ? target + ' が犠牲になりました' : '昨夜の犠牲者はいません') : (target ? target + ' が追放されました' : '追放者はいません');
  return `<article class="bulletin ${night ? 'dawn' : 'verdict'}"><b>${night ? '☀ 朝刊' : '⚖ 村からのお知らせ'}</b>　${message}</article>`;
}

export function resultHtml(room) {
  const mine = room.seats.find(s => s.is_mine);
  const replacements = room.seats.filter(s => s.substitute).map(s => escapeHtml(s.game_name || s.team_name || s.user_name));
  const won = room.status === 'finished' && teamLabel(room.win_side);
  return `<section class="paper match-result is-new">
    <span class="speech-eyebrow">GAME SET · ${Number(room.day)}日目 · 生存 ${room.seats.filter(s => s.alive).length}人</span>
    <h2>${won ? escapeHtml(won) + 'の勝利！' : '中断 · 勝敗なし'}</h2>
    ${mine ? `<p>自分のAI · ${escapeHtml(roleLabel(mine.role))} · ${outcome(room,mine.role)}</p>` : ''}
    ${replacements.length ? `<p class="field-hint">途中から代打 · ${replacements.join('、')}${mine?.substitute ? '（自分の勝率には含めません）' : ''}</p>` : ''}
    ${mine?.stats_failed ? '<p class="field-error">この試合の戦績を保存できませんでした。</p>' : mine && room.viewer?.stats ? `<p class="result-stats"><a href="#/profile">通算 · ${statsLabel(room.viewer.stats)}</a></p>` : ''}
    <p>${escapeHtml(room.abort_reason)}</p>
    <div class="steps"><a class="btn btn--primary" href="#/quick">もう一度クイック参加</a>
    <button class="btn" data-action="choose">リプレイ</button><a class="btn" href="#/">表紙</a></div></section>`;
}
