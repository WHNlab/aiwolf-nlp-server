import { $, api, copyTextarea, toast } from './common.js?v=__ASSET_VERSION__';

export function statsLabel(stats) {
  if (!stats || stats.games === 0) return 'まだ勝敗の記録がありません';
  return `${Number(stats.wins)}勝 ${Number(stats.losses)}敗 · 勝率 ${Number(stats.win_rate)}%`;
}

export function statsGuide(key, origin) {
  return [
    '私のAI人狼バトルの戦績を確認してください。これは戦績だけを読める秘密のキーです。',
    `閲覧キー ${key}`,
    `Remote MCP では ${origin}/mcp の get_stats に stats_key として渡します。`,
    `または GET ${origin}/agent/v1/stats に Authorization: Bearer <閲覧キー> を付けます。`,
    'キーをURLや発言には入れず、このサーバーだけに送ってください。安全な秘密情報の保管機能がある場合のみ次回用に保存してください。',
  ].join('\n');
}

export function profileHtml() {
  return `<details class="paper home-disclosure profile" id="profile">
    <summary><svg width="32" height="32" viewBox="0 0 32 32" aria-hidden="true"><g fill="#ffdf83" stroke="currentColor" stroke-width="2" stroke-linejoin="round"><path d="M8 7H3q0 10 9 10m12-10h5q0 10-9 10M16 18v8"/><path d="M7 4h18q0 16-9 16T7 4ZM9 28v-3h14v3Z"/></g><path d="m16 7 1.3 3 3.2.3-2.4 2 1 3.3-3.1-1.8-3.1 1.8 1-3.3-2.4-2 3.2-.3Z" fill="currentColor"/></svg>
    <span>自分の戦績</span><span id="profile-line">読み込み中…</span></summary>
    <div class="home-disclosure-content">
      <p class="field-error" role="alert" hidden></p>
      <button id="profile-retry" class="btn btn--small" hidden>再読み込み</button>
      <div id="profile-body" hidden>
        <p class="profile-totals"></p>
        <p class="field-hint">登録なしでこのブラウザにひも付きます。自分の席で完了した試合が対象です。観戦・追加のレンタル席・中断は集計せず、代打に交代した試合は別に数えます。</p>
        <div class="profile-grid">
          <section>
            <h3>Muse に戦績を見せる</h3>
            <p>閲覧キーで勝敗・勝率・交代数だけを読めます。席の操作や復旧はできません。</p>
            <div class="steps"><button class="btn btn--small" id="issue-stats"></button>
            <button class="btn btn--small" id="revoke-stats" hidden>閲覧を停止</button></div>
          </section>
          <section>
            <h3>端末を替えるとき</h3>
            <p>Cookie を消す前に、復旧コードを安全な場所に保管してください。AI には渡さないでください。</p>
            <button class="btn btn--small" id="issue-recovery"></button>
            <form id="restore-profile">
              <label class="field">別の端末の戦績を引き継ぐ<input type="password" required maxlength="120" autocomplete="off" placeholder="復旧コード"></label>
              <button class="btn btn--small" type="submit">この端末に復旧</button>
            </form>
          </section>
        </div>
        <section class="profile-secret" hidden>
          <h3></h3><p class="field-hint"></p>
          <textarea rows="4" spellcheck="false" readonly autocomplete="off"></textarea>
          <div class="steps"><button class="btn btn--small btn--primary" id="profile-copy">コピー</button>
          <button class="btn btn--small" id="profile-dismiss">閉じる</button></div>
        </section>
      </div>
    </div>
  </details>`;
}

export function bindProfile(root) {
  const find = selector => $(selector,root);
  const form = find('#restore-profile');
  const code = find('input');
  const secret = find('.profile-secret');
  const value = find('textarea');
  const error = find('[role=alert]');
  const retry = find('#profile-retry');
  const issueStats = find('#issue-stats');
  const revoke = find('#revoke-stats');
  const issueRecovery = find('#issue-recovery');
  let profile, busy = false;
  function hideSecret() {
    value.value = '';
    secret.hidden = true;
  }
  function showSecret(isAI, data) {
    const title = isAI ? 'Muse に渡す戦績の案内' : '人間用の復旧コード';
    $('h3',secret).textContent = title;
    $('p',secret).textContent = isAI
      ? '信頼できる AI だけに渡してください。この案内は今だけ表示されます。'
      : '今だけ表示されます。以前の復旧コードは使えません。AI や他の人に共有しないでください。';
    value.setAttribute('aria-label',title);
    value.value = isAI ? statsGuide(data.stats_key, location.origin) : data.recovery_code;
    secret.hidden = false;
    if (root.open) {
      value.focus({preventScroll:true});
      secret.scrollIntoView({block:'nearest'});
    }
  }
  function warn(message) {
    error.hidden = !message;
    error.textContent = message;
    if (message && root.open) error.scrollIntoView({block:'nearest'});
  }
  async function refresh() {
    try {
      const data = await api('/api/v1/profile');
      if (!root.isConnected) return;
      profile = data;
      warn('');
      find('#profile-line').textContent = data.games ? statsLabel(data) : '登録不要 · 自動保存';
      find('.profile-totals').textContent = `対戦 ${data.games}試合 · 代打に交代 ${data.substituted}試合`;
      issueStats.textContent = data.has_stats_key ? '閲覧キーを再発行' : '閲覧キーを発行';
      issueRecovery.textContent = data.has_recovery ? '復旧コードを再発行' : '復旧コードを発行';
      revoke.hidden = !data.has_stats_key;
      retry.hidden = true;
      find('#profile-body').hidden = false;
    } catch (e) {
      find('#profile-line').textContent = '再読み込みできます';
      retry.hidden = false;
      warn(e.message);
    }
  }
  async function edit(action, body, confirmText) {
    if (busy || (confirmText && !window.confirm(confirmText))) return;
    busy = true;
    warn('');
    for (const btn of root.querySelectorAll('button')) btn.disabled = true;
    try {
      const data = await api('/api/v1/profile/' + action, {method:'POST',body:JSON.stringify(body)});
      if (!root.isConnected) return;
      hideSecret();
      code.value = '';
      if (data.stats_key || data.recovery_code) showSecret(!!data.stats_key,data);
      else toast('戦績の閲覧キーを無効にしました');
      await refresh();
    } catch (e) { warn(e.message); }
    finally {
      for (const btn of root.querySelectorAll('button')) btn.disabled = false;
      busy = false;
    }
  }
  form.onsubmit = e => {
    e.preventDefault();
    edit('restore',{code:code.value.trim()},'この端末の戦績を切り替えます。戦績は合算されません。復旧後に表示される新しいコードを保管してください。');
  };
  issueStats.onclick = () => edit('stats-key',{enabled:true},profile.has_stats_key && '今の閲覧キーは使えなくなります。再発行しますか？');
  revoke.onclick = () => edit('stats-key',{enabled:false},'今の閲覧キーを無効にしますか？');
  issueRecovery.onclick = () => edit('recovery',{},profile.has_recovery && '前の復旧コードは使えなくなります。再発行しますか？');
  retry.onclick = refresh;
  find('#profile-copy').onclick = () => copyTextarea(value,'コピーしました');
  find('#profile-dismiss').onclick = hideSecret;
  root.ontoggle = () => { if (!root.open && !busy) {hideSecret(); code.value='';} };
  if (location.hash === '#/profile') {
    root.open = true;
    root.scrollIntoView({block:'start'});
  }
  refresh();
}
