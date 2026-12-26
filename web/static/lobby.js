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

export async function shareUrl(url, { clipboard, notify, ask }) {
  try {
    await clipboard.writeText(url);
    notify('招待URLをコピーしました');
  } catch (_) {
    // HTTPのLAN接続などでは clipboard が無いため、選択できる形で見せる。
    ask('コピーできませんでした。招待URLを手動でコピーしてください', url);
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
