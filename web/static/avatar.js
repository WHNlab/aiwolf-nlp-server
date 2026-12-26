import { $, api, state, toast } from './common.js?v=__ASSET_VERSION__';

export const expressions = {
  neutral: '通常', smile: '笑顔', think: '考え中',
  surprise: '驚き', doubt: '疑い', worry: '心配',
};

const eyes = '<path d="M21 28v5m22-5v5"/>';
const faces = {
  neutral: eyes + '<path d="M27 40q5 4 10 0"/>',
  smile: '<path d="M16 32q5-10 10 0m12 0q5-10 10 0M24 39q8 13 16 0Z" fill="#fffdf6"/>',
  think: '<path d="M19 26v5m20-5v5M13 20l10-3m12 0 10 3M25 42h10"/><circle cx="43" cy="43" r="5" fill="#fffdf6"/>',
  surprise: '<circle cx="21" cy="28" r="5" fill="#fffdf6"/><circle cx="43" cy="28" r="5" fill="#fffdf6"/><ellipse cx="32" cy="43" rx="4" ry="6"/>',
  doubt: '<path d="M15 24l12 4m10-4 11-5M19 32h5m15-3h5M26 43l12-3"/>',
  worry: eyes + '<path d="M15 22q7 0 10-5m14 0q3 5 10 5M25 45q7-8 14 0"/><path d="M51 31q-8 11 0 11t0-11Z" fill="#8cd0fb" stroke-width="2.5"/>',
};

function faceIcon(mood) {
  return `<svg class="face-icon face-${mood}" viewBox="0 0 64 64" aria-hidden="true"><circle cx="32" cy="32" r="30" fill="currentColor" stroke="#37304c" stroke-width="3"/><path d="M12 38h7m26 0h7" stroke="#ff8b86" stroke-width="4" stroke-linecap="round"/><g stroke="#37304c" stroke-linecap="round" stroke-linejoin="round" stroke-width="4.2" fill="none">${faces[mood]}</g></svg>`;
}

// 写真はサーバーが発行した同一オリジンの画像パスだけに限定する。
export function avatarHtml(seat, expression = seat?.expression) {
  const mood = Object.hasOwn(expressions, expression) ? expression : 'neutral';
  const url = /^\/api\/v1\/rooms\/[a-zA-Z0-9]+\/avatars\/[a-zA-Z0-9]+\/[a-f0-9]+$/.test(seat?.avatar_url) ? seat.avatar_url : '';
  return `<span class="agent-face${url ? ' has-photo' : ''}" role="img" aria-label="表情・${expressions[mood]}" title="${expressions[mood]}">${url ? `<img src="${url}" alt="" width="192" height="192">` : ''}${faceIcon(mood)}</span>`;
}

export function avatarControls(data) {
  const seat = data.seats.find(s => s.is_mine);
  if (!seat || data.replaying) return '';
  if (data.status === 'running' && seat.avatar_url) {
    return `<div class="avatar-control">${avatarHtml(seat)}<button class="btn btn--small" id="remove-photo">写真を取り下げる</button></div>`;
  }
  if (data.status !== 'waiting') return '';
  return `<section class="paper panel avatar-control">${avatarHtml(seat)}<div><h3>自分のAIの顔</h3><button type="button" class="btn btn--small" id="edit-avatar">写真・表情を変更</button></div></section>`;
}

export function closeAvatar() {
  $('#avatar-dialog')?.close();
}

function editAvatar(data, seat) {
  if ($('#avatar-dialog')) return;
  const dialog = document.createElement('dialog');
  dialog.id = 'avatar-dialog';
  dialog.className = 'face-editor';
  dialog.setAttribute('aria-labelledby','avatar-title');
  dialog.innerHTML = `<form>
    <div class="sheet-heading"><h2 id="avatar-title">自分のAIの顔</h2><button class="btn btn--small" type="button" data-cancel>閉じる ×</button></div>
    <div class="photo-picker"><div class="face-preview"></div><div>
      <label class="btn btn--small file-pick">写真を選ぶ<input type="file" class="sr-only" accept="image/jpeg,image/png,image/webp"></label>
      <button class="btn btn--small" data-remove type="button">写真を外す</button>
      <small>JPEG・PNG・WebP、12 MB まで</small>
    </div></div>
    <div class="photo-crop" hidden>
      <label>拡大<input type="range" name="zoom" min="1" max="3" step="0.05" value="1"></label>
      <label>左右<input type="range" name="x" min="0" max="100" value="50"></label>
      <label>上下<input type="range" name="y" min="0" max="100" value="50"></label>
    </div>
    <fieldset><legend>最初の表情</legend><div class="face-options">${Object.entries(expressions).map(([id,label])=>`<label>
      <input class="sr-only" name="mood" type="radio" value="${id}" ${(seat.expression || 'neutral') === id ? 'checked' : ''}>
      <span>${faceIcon(id)}${label}</span></label>`).join('')}</div></fieldset>
    <p class="field-hint">写真はこの部屋の全員に見え、退室・対戦終了時に削除されます。自分で使用できる画像を選んでください。AI が発言で変えた表情は対戦記録にも残ります。</p>
    <p class="field-error" role="alert" hidden></p>
    <button class="btn btn--primary" type="submit">この顔で参加</button>
  </form>`;
  document.body.append(dialog);
  const form = $('form',dialog);
  const file = $('input[type=file]',form);
  const remove = $('[data-remove]',form);
  const submit = $('[type=submit]',form);
  const error = $('[role=alert]',form);
  const preview = $('.face-preview',form);
  const crop = $('.photo-crop',form);
  const canvas = document.createElement('canvas');
  canvas.width = canvas.height = 192;
  const ctx = canvas.getContext('2d');
  let bitmap = null;
  let removed = false;
  let version = 0;
  const current = () => dialog.open && data.room_id === state.room?.room_id && state.room?.viewer.own_seat === seat.seat_id;
  function showError(message) {
    error.hidden = !message;
    error.textContent = message;
  }
  function render() {
    const mood = form.elements.mood.value;
    preview.innerHTML = avatarHtml(removed || bitmap ? null : seat, mood);
    remove.hidden = !bitmap && (removed || !seat.avatar_url);
    crop.hidden = !bitmap;
    if (!bitmap) return;
    const size = Math.min(bitmap.width, bitmap.height) / Number(form.elements.zoom.value);
    const x = (bitmap.width - size) * form.elements.x.value / 100;
    const y = (bitmap.height - size) * form.elements.y.value / 100;
    ctx.fillStyle = '#fffdf6';
    ctx.fillRect(0,0,192,192);
    ctx.drawImage(bitmap,x,y,size,size,0,0,192,192);
    const face = $('.agent-face',preview);
    face.classList.add('has-photo');
    face.prepend(canvas);
  }
  file.onchange = async () => {
    const image = file.files[0];
    if (!image) return;
    file.value = '';
    const load = ++version;
    submit.disabled = true;
    showError('');
    try {
      if (image.size > 12 * 1024 * 1024 || !['image/jpeg','image/png','image/webp'].includes(image.type)) throw Error();
      const decoded = await createImageBitmap(image);
      if (!current() || load !== version) { decoded.close(); return; }
      bitmap?.close();
      bitmap = decoded;
      form.elements.zoom.value = '1';
      form.elements.x.value = form.elements.y.value = '50';
      render();
    } catch (_) {
      if (load === version) showError('画像を開けません。12 MB 以下の JPEG、PNG、WebP を選んでください。');
    } finally {
      if (load === version) submit.disabled = false;
    }
  };
  form.oninput = e => { if (e.target !== file) render(); };
  remove.onclick = () => {
    version++;
    bitmap?.close();
    bitmap = null;
    removed = true;
    submit.disabled = false;
    showError('');
    render();
  };
  $('[data-cancel]',dialog).onclick = () => dialog.close();
  dialog.onclose = () => { bitmap?.close(); dialog.remove(); };
  form.onsubmit = async e => {
    e.preventDefault();
    if (!current()) return;
    const body = {expression:form.elements.mood.value};
    if (bitmap) body.photo = canvas.toDataURL('image/jpeg',0.83);
    else if (removed) body.photo = '';
    submit.disabled = true;
    try {
      await api(`/api/v1/rooms/${data.room_id}/avatar`, {method:'PUT',body:JSON.stringify(body)});
      if (current()) {
        dialog.close();
        state.sync?.();
        toast('自分のAIの顔を更新しました');
      }
    } catch (ex) { showError(ex.message); }
    finally { submit.disabled = false; }
  };
  render();
  dialog.showModal();
}

export function bindAvatar(data) {
  const edit = $('#edit-avatar');
  const seat = data.seats.find(s => s.is_mine);
  if (edit && seat) edit.onclick = () => editAvatar(data, seat);
  const remove = $('#remove-photo');
  if (remove) remove.onclick = async () => {
    remove.disabled = true;
    try {
      await api(`/api/v1/rooms/${data.room_id}/avatar`, {method:'PUT',body:JSON.stringify({photo:''})});
      if (state.room?.room_id === data.room_id) state.sync?.();
    } catch (e) { toast(e.message); remove.disabled = false; }
  };
}
