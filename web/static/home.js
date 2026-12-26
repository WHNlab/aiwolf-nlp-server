// トップページのフォームで使う、DOMの状態に依存しやすい処理。

// プリセット取得に失敗するとラジオが無いため、form.agent_count は参照しない。
export function selectedAgentCount(form, FormDataImpl = FormData) {
  return Number(new FormDataImpl(form).get('agent_count') || 5);
}

export function showPresets(presets, { cards, submit, retry }) {
  cards.innerHTML = presets.map(p => `
    <label class="radio-card">
      <input type="radio" name="agent_count" value="${Number(p.agent_count)}" ${p.agent_count === 5 ? 'checked' : ''}>
      <span class="card-inner">${Number(p.agent_count)}人<small>${p.mode === 'freeform' ? 'グループチャット' : 'ターン制'}</small></span>
    </label>`).join('') || '<p class="field-hint">プリセットを読み込めませんでした</p>';
  submit.disabled = presets.length === 0;
  retry.hidden = presets.length > 0;
}
