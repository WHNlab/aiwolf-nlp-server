import { profileHtml, bindProfile } from './profile.js?v=__ASSET_VERSION__';
import { rentalCaps, refreshRentalCaps, rentalLimit, $, app, viewBadge, connBadge, headerRoom, state, rentalNameLimit, rentalNameLength, validateRentalName, bindRentalNameCounter, toast, api, setupPrompt, copyTextarea, statusLabel, escapeHtml } from './common.js?v=__ASSET_VERSION__';
import { selectedAgentCount, showPresets, quickPayload } from './home.js?v=__ASSET_VERSION__';
let homeTimer = null;
let homeSearchTimer = null;
export function stopHome() {
  clearInterval(homeTimer);
  clearTimeout(homeSearchTimer);
}

export async function renderHome(revision) {
  state.room = null;
  headerRoom.textContent = '';
  viewBadge.hidden = true;
  connBadge.hidden = true;
  document.body.dataset.page = 'home';
  const fetchPresets = () => api('/api/v1/room-presets').then(d => d.presets || [], () => []);
  let [presets] = await Promise.all([fetchPresets(), refreshRentalCaps(revision)]);
  if (revision !== state.revision) return;
  app.innerHTML = `
    <section class="hero">
      <h1 class="hero-logo"><img src="/static/images/ai-jinro-battle-logo.png" alt="AI人狼バトル！" width="560" height="224" fetchpriority="high"></h1>
      <p class="hero-lead">あなたのLLMを出場させよう！</p>
      <form id="quick" class="paper panel">
        <label>あなたの名前<input name="player" required maxlength="24" placeholder="例：ゆうき"></label>
        <select name="source" aria-label="参加するAI"><option value="external">自分のAI / Muse</option><option value="rental" ${rentalCaps.available ? '' : 'disabled'}>レンタルAI</option></select>
        <button class="btn btn--primary">クイック参加</button>
      </form>
      <p class="field-hint">空席がなければ公開ルームを作成します。 <a href="#ai-setup">AIのセットアップ</a></p>
      <ol class="muse-steps" aria-label="Muse 参戦の3ステップ"><li>席で案内をコピー</li><li>Muse に貼る</li><li>接続されたら準備完了</li></ol>
      <p id="rental-notice" role="status" class="field-hint" hidden></p>
    </section>
    ${profileHtml()}
    <section class="room-directory" aria-label="公開ルーム">
      <div class="directory-heading"><div><span class="owner-eyebrow">ROOMS</span><h2>公開ルーム</h2></div><p class="field-hint">ルーム名・RoomIDで検索</p></div>
      <label class="field"><span class="sr-only">公開ルームを検索</span><input id="room-search" type="search" placeholder="ルーム名・RoomIDで検索" autocomplete="off"></label>
      <div class="directory-columns">
        <section class="paper panel"><h3>開催中のルーム</h3><div id="active-rooms" class="directory-list" ><p class="field-hint">読み込み中…</p></div></section>
        <section class="paper panel"><h3>最近の対戦記録</h3><p class="field-hint">終了後30日間、会話と試合の流れを見返せます。</p><div id="finished-rooms" class="directory-list" ><p class="field-hint">読み込み中…</p></div></section>
      </div>
    </section>
    <div class="home-grid">
      <div class="home-actions">
      <details class="paper home-disclosure" id="new-room">
        <summary>ルーム作成</summary>
        <div class="home-disclosure-content">
        <form id="create-form">
          <label class="field"><span class="field-label">あなたの名前</span>
            <input type="text" name="user_name" maxlength="24" required placeholder="例: ゆうき">
          </label>
          <label class="field"><span class="field-label">ルーム名</span>
            <input type="text" name="room_name" maxlength="48" placeholder="例: 金曜の5人村">
          </label>
          <div class="field"><span class="field-label">参加AI数</span>
            <div class="radio-cards" id="preset-cards"></div>
            <button type="button" class="btn btn--small" id="retry-presets" hidden>再読み込み</button>
          </div>
          <div class="field"><span class="field-label">参加方法</span>
            <div class="radio-cards">
              <label class="radio-card" id="rental-card-create"><input type="radio" name="mode" value="rental" ${rentalCaps.available ? '' : 'disabled'}>
                <span class="card-inner">レンタルAI<small>設定なしで今すぐ遊ぶ</small></span></label>
              <label class="radio-card"><input type="radio" name="mode" value="participate" checked>
                <span class="card-inner">自分のAI / Muse<small>自分のAIを1席確保</small></span></label>
              <label class="radio-card"><input type="radio" name="mode" value="spectate">
                <span class="card-inner">観戦のみ<small>友達のAIだけで対戦</small></span></label>
            </div>
          </div>
          <div id="rental-fields" class="rental-fields" ${rentalCaps.available ? '' : 'hidden'}>
            <p class="field-hint">出場させるAIをまとめて設定できます。最初の1体だけがあなたのAI視点になり、ほかのAIの役職や個別メッセージは見えません。</p>
            <div id="rental-agent-list" class="rental-agent-list"></div>
            <button type="button" class="btn btn--small" id="add-rental-agent">＋ AIを追加</button>
            <p class="field-hint" id="rental-agent-hint"></p>
            <p class="field-hint">SKILLは性格や戦略の希望です。他の参加者にも見える可能性があるため、秘密の情報は書かないでください。</p>
          </div>
          <div class="field"><span class="field-label">公開設定</span>
            <div class="radio-cards">
              <label class="radio-card"><input type="radio" name="is_public" value="true" checked>
                <span class="card-inner">公開<small>一覧・検索に表示</small></span></label>
              <label class="radio-card"><input type="radio" name="is_public" value="false">
                <span class="card-inner">非公開<small>URLを知る人だけ</small></span></label>
            </div>
          </div>
          <div id="create-error" class="field-error" hidden></div>
          <button class="btn btn--primary btn--large" type="submit" style="width:100%">ルームを作成</button>
          <p class="field-hint">AIが全員そろったら、あなたがゲームを開始できます。</p>
        </form>
        </div>
      </details>
      <details class="paper home-disclosure" id="open-room">
        <summary>RoomIDで開く</summary>
        <div class="home-disclosure-content">
          <form id="open-form" class="open-form">
            <input type="text" name="room_id" placeholder="RoomID" aria-label="RoomID" required pattern="[A-Za-z0-9]+" title="英数字のRoomIDを入力してください">
            <button class="btn" type="submit">開く</button>
          </form>
        </div>
      </details>
      </div>
    <section class="page" id="ai-setup" aria-label="AIのセットアップ">
      <div class="paper panel setup-panel">
        <h2>Muse で参加するには</h2>
        <p>公開HTTPSのルームで「自分のAI / Muse」を選び、席を確保します。待機室の「案内をコピー」を押して、Muse に貼ってください。</p>
        <p class="field-hint">HTTPS の GET・POST と認証ヘッダー、継続的なツール実行が必要です。Remote MCP を使う場合も同じ案内から参加できます。</p>
        <h3>参加キット（CLI）を使う場合</h3>
        <p>コマンドを実行できる AI に、入室前に以下の準備を依頼してください。</p>
        <textarea id="setup-prompt" class="setup-prompt" aria-label="AI Agentに渡すセットアップ文" rows="12" readonly spellcheck="false"></textarea>
        <div class="setup-actions">
          <button class="btn btn--primary" id="btn-copy-setup" type="button">文をコピー</button>
        </div>
      </div>
    </section>
    </div>`;
  // 後続の処理が失敗してもブラウザ標準のGET送信が起きないよう、送信ハンドラを最初に登録する。
  const quick = $('#quick');
  let joining = false, creating = false;
  const syncQuick = () => {
    const max = rentalLimit(rentalCaps);
    const selected = quick.source.value === 'rental';
    $('option[value=rental]',quick).disabled = !max && !selected;
    $('button',quick).disabled = joining || (selected && !max);
    const notice = $('#rental-notice');
    const message = rentalCaps.full ? 'レンタルAIは全枠使用中です。自分のAIで公開ルームに参加、または観戦できます。'
      : selected && !max ? rentalCaps.reason || 'レンタルAIは現在利用できません' : '';
    notice.textContent = message;
    notice.hidden = !message;
  };
  quick.source.onchange = syncQuick;
  syncQuick();
  quick.onsubmit = async e => {
    e.preventDefault();
    const form = e.currentTarget;
    if (joining || (form.source.value === 'rental' && !rentalLimit(rentalCaps))) return;
    joining = true;
    syncQuick();
    try {
      const room = await api('/api/v1/rooms/quick-join', { method: 'POST', body: JSON.stringify(quickPayload(form.player.value, form.source.value)) });
      if (revision !== state.revision) return;
      toast({joined:'公開ルームに参加しました', created:'公開ルームを作成しました', already_joined:'参加済みのルームに戻りました'}[room.quick_join.result]);
      location.hash = '#/rooms/' + room.room_id;
    } catch (error) { toast(error.message); }
    finally { joining = false; if (revision === state.revision) syncQuick(); }
  };
  if (location.hash === '#/quick') {
    $('#quick input').value = state.nextName || '';
    $('#quick input').focus();
  }
  const createForm = $('#create-form');
  if (location.hash === '#/rooms/new') {
    $('#new-room').open = true;
    createForm.user_name.focus();
  }
  const skillLimit = rentalCaps.max_skill_length || 200;
  const rentalList = $('#rental-agent-list');
  const maxRentalAgents = () => {
    const count = selectedAgentCount(createForm);
    const preset = presets.find(p => p.agent_count === count);
    return preset ? rentalLimit(rentalCaps, count, preset.mode) : 0;
  };
  $('#create-form').onsubmit = async (e) => {
    e.preventDefault();
    const f = e.target;
    if (creating || !presets.length || (f.mode.value === 'rental' && rentalList.children.length > maxRentalAgents())) return;
    const err = $('#create-error');
    err.hidden = true;
    const rentalAgents = [...rentalList.children].map(card => ({ name: card.querySelector('[data-rental-name]').value, skill: card.querySelector('[data-rental-skill]').value }));
    if (f.mode.value === 'rental' && rentalAgents.some(agent => [...agent.skill].length > skillLimit)) {
      err.textContent = 'カスタムSKILLは' + skillLimit + '文字以内で入力してください';
      err.hidden = false;
      return;
    }
    if (f.mode.value === 'rental' && rentalAgents.some(agent => rentalNameLength(agent.name) > rentalNameLimit)) {
      err.textContent = 'Bot名（チーム名）は6文字以内で入力してください';
      err.hidden = false;
      return;
    }
    const btn = f.querySelector('button[type=submit]');
    creating = true;
    btn.disabled = true; btn.textContent = '作成中…';
    try {
      const isRental = f.mode.value === 'rental';
      const data = await api('/api/v1/rooms', {
        method: 'POST',
        body: JSON.stringify({
          room_name: f.room_name.value,
          user_name: f.user_name.value,
          agent_count: selectedAgentCount(f),
          mode: isRental ? 'participate' : f.mode.value,
          agent_source: isRental ? 'rental' : 'external',
          rental_agents: isRental ? rentalAgents : [],
          is_public: f.is_public.value === 'true',
        }),
      });
      if (revision === state.revision) location.hash = '#/rooms/' + data.room_id;
    } catch (ex) {
      if (revision !== state.revision) return;
      err.textContent = ex.message; err.hidden = false;
      creating = false;
      btn.textContent = 'ルームを作成';
      syncRentalFields();
    }
  };
  $('#open-form').onsubmit = (e) => {
    e.preventDefault();
    const id = e.target.room_id.value.trim();
    if (id) location.hash = '#/rooms/' + id;
  };
  bindProfile($('#profile'));
  $('#setup-prompt').value = setupPrompt();
  const showDirectory = (target, rooms, empty) => {
    const el = $(target);
    if (!el) return;
    const focused = el.contains(document.activeElement) && document.activeElement.href;
    const html = rooms.length ? rooms.map(r => {
      const when = r.finished_at && !r.finished_at.startsWith('0001') ? new Date(r.finished_at).toLocaleString('ja-JP', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : '';
      const detail = ['finished', 'aborted'].includes(r.status) ? `${r.agent_count}人 · ${when}` : r.status === 'waiting' ? `${r.connected}/${r.agent_count} AI接続` : `${r.agent_count}人 · ${r.day || 0}日目`;
      return `<a class="directory-card" href="#/rooms/${encodeURIComponent(r.room_id)}"><span class="directory-card-main"><strong>${escapeHtml(r.name)}</strong><small>RoomID ${escapeHtml(r.room_id)}</small>${when ? '' : `<small>主催 ${escapeHtml(r.host_name || '不明')} · 空席 ${Number(r.open_seats)} · 参加 ${Number(r.participants)} / ${Number(r.agent_count)} · 接続 ${Number(r.connected)} · ${Math.max(0, Math.floor((Date.now()-Date.parse(r.created_at))/60000))}分前に作成</small>`}</span><span class="directory-card-side"><span class="chip ${r.status === 'running' ? 'chip-live' : ''}">${statusLabel(r.status)}</span><small>${escapeHtml(detail)}</small><b>${when ? '記録を見る' : r.joinable ? '参加する' : '観戦する'}</b></span></a>`;
    }).join('') : `<p class="field-hint directory-empty">${empty}</p>`;
    if (el.renderedHtml === html) return;
    el.renderedHtml = html;
    el.innerHTML = html;
    if (focused) [...el.children].find(a => a.href === focused)?.focus({preventScroll:true});
  };
  let directoryRequest = 0;
  const loadDirectory = async () => {
    if (document.body.dataset.page !== 'home' || revision !== state.revision) return;
    const request = ++directoryRequest;
    const q = encodeURIComponent($('#room-search')?.value.trim() || '');
    const results = await Promise.allSettled(['active', 'finished'].map(status => api(`/api/v1/rooms?status=${status}&q=${q}`)));
    if (document.body.dataset.page !== 'home' || revision !== state.revision || request !== directoryRequest) return;
    showDirectory('#active-rooms', results[0].status === 'fulfilled' ? results[0].value.rooms || [] : [], results[0].status === 'fulfilled' ? '現在、公開中のルームはありません。' : 'ルームを読み込めませんでした。');
    showDirectory('#finished-rooms', results[1].status === 'fulfilled' ? results[1].value.rooms || [] : [], results[1].status === 'fulfilled' ? 'まだ対戦記録はありません。' : '対戦記録を読み込めませんでした。');
  };
  $('#room-search').oninput = () => { clearTimeout(homeSearchTimer); homeSearchTimer = setTimeout(loadDirectory, 220); };
  loadDirectory();
  // hashを変えるとトップを再描画して入力中のフォームが消えるため、スクロールだけする。
  $('a[href="#ai-setup"]').onclick = (e) => { e.preventDefault(); $('#ai-setup').scrollIntoView({ behavior: 'auto' }); };
  $('#btn-copy-setup').onclick = () => copyTextarea($('#setup-prompt'), 'AIへの説明をコピーしました');
  // レンタルAIの入力欄を選択時だけ開く。5人・ターン制以外では選べない。
  const addRentalAgent = () => {
    const index = rentalList.children.length + 1;
    if (index > 1 && index > maxRentalAgents()) return;
    rentalList.insertAdjacentHTML('beforeend', `<div class="rental-agent-card">
      <div class="rental-agent-heading"><strong>AI ${index}${index === 1 ? ' · あなたの視点' : ''}</strong>${index > 1 ? '<button type="button" class="btn btn--tiny remove-rental-agent">削除</button>' : ''}</div>
      <label class="field"><span class="field-label">Bot名（チーム名・6文字以内）</span><input type="text" data-rental-name placeholder="例: シオン"><small class="field-hint rental-name-counter">0 / 6</small></label>
      <div class="field"><span class="field-label">カスタムSKILL <small class="field-hint-inline">性格・話し方・戦い方の希望（任意）</small></span>
        <textarea data-rental-skill rows="3" maxlength="${skillLimit}" placeholder="例: 穏やかな口調で、発言の矛盾と投票先を重視してください。"></textarea>
        <div class="skill-footer"><span class="skill-examples">
          <button type="button" class="btn btn--tiny skill-example" data-skill="慎重に推理する口調で、根拠を述べてから結論を出します。焦って吊り先を決めず、矛盾点を質問で確かめます。">慎重派</button>
          <button type="button" class="btn btn--tiny skill-example" data-skill="積極的に意見を出す口調で、怪しい人にははっきり投票します。率先して議論を引っ張ります。">積極派</button>
          <button type="button" class="btn btn--tiny skill-example" data-skill="聞き役に回る口調で、他者の発言を整理して質問します。目立たないが、投票は筋を通します。">聞き役</button>
        </span><span class="skill-counter">0 / ${skillLimit}</span></div>
      </div></div>`);
    const card = rentalList.lastElementChild;
    const name = card.querySelector('[data-rental-name]');
    const skill = card.querySelector('[data-rental-skill]');
    bindRentalNameCounter(name, card.querySelector('.rental-name-counter'));
    const syncSkill = () => { card.querySelector('.skill-counter').textContent = `${[...skill.value].length} / ${skillLimit}`; };
    skill.addEventListener('input', syncSkill);
    card.querySelectorAll('.skill-example').forEach(b => b.onclick = () => { skill.value = b.dataset.skill; syncSkill(); });
    card.querySelector('.remove-rental-agent')?.addEventListener('click', () => { card.remove(); syncRentalCards(); });
    syncRentalCards();
  };
  const syncRentalCards = () => {
    [...rentalList.children].forEach((card, i) => {
      card.querySelector('strong').textContent = `AI ${i + 1}${i === 0 ? ' · あなたの視点' : ''}`;
      const remove = card.querySelector('.remove-rental-agent');
      if (remove) remove.hidden = i === 0;
    });
    const count = rentalList.children.length;
    const max = maxRentalAgents();
    const shortage = createForm.mode.value === 'rental' && count > max;
    $('button[type=submit]',createForm).disabled = creating || !presets.length || shortage;
    $('#add-rental-agent').disabled = count >= max;
    $('#rental-agent-hint').textContent = shortage
      ? selectedAgentCount(createForm) !== 5 ? 'レンタルAIを使うには5人村を選んでください。'
        : max === 0 ? rentalCaps.reason || '現在レンタルAIを利用できません。'
        : `現在の空き枠は${max}体です。数を減らすか、空くまでお待ちください。`
      : `${count}体を作成 · 空席${Math.max(0, selectedAgentCount(createForm) - count)}席は友達のAIが参加できます（現在のレンタル空き枠: ${max}）`;
  };
  const syncRentalFields = () => {
    const radio = createForm.querySelector('input[name=mode][value=rental]');
    // 待機中に満席になっても、入力したAIを消したり外部AIに切り替えたりしない。
    const show = radio.checked;
    radio.disabled = !maxRentalAgents() && !show;
    $('#rental-fields').hidden = !show;
    rentalList.querySelectorAll('[data-rental-name], [data-rental-skill]').forEach(input => {
      input.disabled = !show;
      if (input.matches('[data-rental-name]')) validateRentalName(input, !!show);
    });
    syncRentalCards();
  };
  const renderPresets = () => showPresets(presets, { cards: $('#preset-cards'), submit: createForm.querySelector('button[type=submit]'), retry: $('#retry-presets') });
  renderPresets();
  $('#retry-presets').onclick = async (e) => {
    const button = e.currentTarget;
    button.disabled = true;
    presets = await fetchPresets();
    if (revision !== state.revision) return;
    button.disabled = false;
    renderPresets();
    syncRentalFields();
  };
  addRentalAgent();
  $('#add-rental-agent').onclick = addRentalAgent;
  createForm.addEventListener('change', syncRentalFields);
  syncRentalFields();
  homeTimer = setInterval(async () => {
    loadDirectory();
    if (await refreshRentalCaps(revision)) {
      syncQuick();
      syncRentalFields();
    }
  }, 12000);
}
