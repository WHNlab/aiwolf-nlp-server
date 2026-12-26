// 内容が変わった領域だけを差し替え、入力欄を他人の入室や接続で作り直さない。
export function patchRegions(regions, next, isBusy = () => false) {
  const changed = new Set();
  for (const [name, el] of Object.entries(regions)) {
    // 入力中の領域は描画済みの内容を残したままにし、次の呼び出しで反映する。
    if (el.renderedHtml === next[name] || isBusy(el)) continue;
    el.innerHTML = next[name];
    el.renderedHtml = next[name];
    changed.add(name);
  }
  return changed;
}

// URLに付いたクエリや余分なフラグメントを、友達に渡すリンクへ持ち込まない。
export const roomUrl = (id, base = location.origin) => new URL('/#/rooms/' + encodeURIComponent(id), base).href;

// 別端末のViewer URLでは席の操作権を求めず、開始後はそのまま公開視点で観戦する。
export function joinFormMode({viewer, status, open_seats}) {
  if (viewer.joined || !['waiting', 'starting'].includes(status)) return null;
  return status === 'waiting' && open_seats > 0 ? 'open' : 'spectate';
}

export function waitingDuration({waiting_deadline, server_time}) {
  const diff = Date.parse(waiting_deadline) - Date.parse(server_time);
  return Number.isFinite(diff) ? Math.max(0, diff) : null;
}

export function waitingLabel(ms) {
  const secs = Math.max(0, Math.ceil(ms / 1000));
  return secs ? `開始期限まで ${Math.floor(secs / 60)}:${String(secs % 60).padStart(2, '0')}` : '開始期限になりました。状態を確認中…';
}

export async function shareUrl(url, { clipboard, notify, ask, label = '招待URL' }) {
  try {
    await clipboard.writeText(url);
    notify(label + 'をコピーしました');
  } catch (_) {
    // HTTPのLAN接続などでは clipboard が無いため、選択できる形で見せる。
    ask(`コピーできませんでした。${label}を手動でコピーしてください`, url);
  }
}

export const resultLabel = r => ({ HUMAN: '人狼ではない', WEREWOLF: '人狼' }[r] || r || '');
export const teamLabel = t => ({ VILLAGER: '村人陣営', WEREWOLF: '人狼陣営', NONE: '' }[t] ?? t ?? '');

export function todo({seats, open_seats, viewer}) {
  const mine = seats.filter(s => s.is_mine || s.is_managed);
  if (mine.some(s => s.rental_state === 'failed')) return '自分のAIの設定を確認し、再試行してください';
  if (mine.some(s => !s.connected)) return '自分のAIの接続を確認しましょう';
  if (open_seats) return `あと${Number(open_seats)}席。友達を招待しましょう`;
  if (seats.some(s => !s.connected)) return 'ほかのAIの接続を待っています';
  return viewer.is_host && viewer.can_start ? '全員そろいました！ ゲームを開始しましょう' : '全員そろいました。部屋主の開始を待っています';
}

export function seatStatus(s) {
  if (s.rental_state === 'failed') return '⚠ 接続失敗';
  if (s.rental_state === 'preparing') return '◷ 準備中';
  if (s.connected) return '✓ 接続済み';
  return s.user_name || s.is_mine || s.source === 'rental' ? '◆ 確保済み・未接続' : '□ 空席';
}

export function receipt(n, advice) {
  if (!advice || n > advice.sent) return '受付状況を確認中';
  return n <= advice.delivered ? 'AIへの通信に同梱済み' : '受付済み';
}
