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
    notify('観戦URLをコピーしました');
  } catch (_) {
    // HTTPのLAN接続などでは clipboard が無いため、選択できる形で見せる。
    ask('コピーできませんでした。観戦URLを手動でコピーしてください', url);
  }
}

export const resultLabel = r => ({ HUMAN: '人狼ではない', WEREWOLF: '人狼' }[r] || r || '');
export const teamLabel = t => ({ VILLAGER: '村人陣営', WEREWOLF: '人狼陣営', NONE: '' }[t] ?? t ?? '');
