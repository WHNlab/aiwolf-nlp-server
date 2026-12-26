// トップページのフォームで使う、DOMの状態に依存しやすい処理。

// プリセット取得に失敗するとラジオが無いため、form.agent_count は参照しない。
export function selectedAgentCount(form, FormDataImpl = FormData) {
  return Number(new FormDataImpl(form).get('agent_count') || 5);
}

export function showPresets(presets, { cards, submit, retry }) {
  const preferred = presets.find(p => p.is_default) || presets[0];
  const roles = { VILLAGER:'村人', WEREWOLF:'人狼', POSSESSED:'狂人', MEDIUM:'霊媒師', SEER:'占い師', BODYGUARD:'狩人' };
  cards.innerHTML = presets.map(p => `
    <label class="radio-card">
      <input type="radio" name="agent_count" value="${Number(p.agent_count)}" ${p === preferred ? 'checked' : ''}>
      <span class="card-inner">${Number(p.agent_count)}人<small>${p.mode === 'freeform' ? 'グループチャット' : 'ターン制'}</small><small>${Object.entries(p.roles || {}).filter(([,n]) => n > 0).map(([r,n]) => (roles[r] || "その他") + Number(n)).join(" · ")}</small></span>
    </label>`).join('') || '<p class="field-hint">プリセットを読み込めませんでした</p>';
  submit.disabled = presets.length === 0;
  retry.hidden = presets.length > 0;
}

export function quickPayload(name, agent_source = 'external') {
  return { name: name.trim(), agent_source, rental_name: '', rental_skill: '', agent_count: 0 };
}
