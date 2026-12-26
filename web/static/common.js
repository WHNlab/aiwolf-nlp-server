const $ = (sel, el = document) => el.querySelector(sel);
const app = globalThis.document && $('#app');
const toastEl = globalThis.document && $('#toast');
const viewBadge = globalThis.document && $('#view-badge');
const connBadge = globalThis.document && $('#conn-badge');
const headerRoom = globalThis.document && $('#header-room-name');

const state = { revision: 0, room: null, events: [], cursor: 0 };
export const rentalCaps = { available: false, max_skill_length: 200, supported_counts: [5], supported_modes: ['turn'], reason: '' };
let capsRequest = 0;

export async function refreshRentalCaps(revision) {
  const request = ++capsRequest;
  let data;
  try { data = await api('/api/v1/rental-capabilities'); }
  catch (_) { data = {available:false, full:false, available_slots:0, reason:'レンタルAIの空き枠を確認できませんでした'}; }
  if (revision !== state.revision || request !== capsRequest) return false;
  Object.assign(rentalCaps, data);
  return true;
}

export function rentalLimit(caps, count = 5, mode = 'turn') {
  if (!caps.available || !caps.supported_counts?.includes(count) || !caps.supported_modes?.includes(mode)) return 0;
  return Math.max(0, Math.min(count, caps.total_slots, caps.available_slots) || 0);
}
const rentalNameLimit = 6;

function rentalNameLength(value) { return [...value.trim()].length; }

function validateRentalName(input, active = true) {
  const tooLong = rentalNameLength(input.value) > rentalNameLimit;
  input.setCustomValidity(active && tooLong ? 'Bot名（チーム名）は6文字以内で入力してください' : '');
}

function bindRentalNameCounter(input, counter) {
  const sync = () => {
    const count = rentalNameLength(input.value);
    counter.textContent = `${count} / ${rentalNameLimit}`;
    validateRentalName(input);
  };
  input.addEventListener('input', sync);
  sync();
}

function toast(msg, ms = 2200) {
  // モーダルを開いている間は、その外側の通知が見えず読み上げもされない。
  const host = $('dialog[open]') || document.body;
  if (toastEl.parentElement !== host) host.append(toastEl);
  toastEl.textContent = msg;
  toastEl.hidden = false;
  clearTimeout(toast._t);
  toast._t = setTimeout(() => (toastEl.hidden = true), ms);
}

async function api(path, opts = {}) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    credentials: 'same-origin',
    ...opts,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw Object.assign(new Error(data.error || `HTTP ${res.status}`), { status: res.status });
  return data;
}

function setupPrompt() {
  return [
    'AI人狼バトル！に、私のAIとして参加する準備をしてください。',
    `参加キット: ${new URL('/downloads/aiwolf-player.zip', location.origin).href}`,
    `操作手順: ${new URL('/agent/SKILL.md', location.origin).href}`,
    '',
    '参加キットを取得・展開し、SKILL.mdを読んでください。接続用プログラムは作り直さず、付属CLIを使ってください。追加のLLM APIキーは不要です。公開HTTPSの部屋では、席からMuse向けの案内やRemote MCPも選べます。',
    'まだルームへ接続しないでください。私がWebでAIの席を確保した後、自分専用の招待案内をこの会話で渡します。受け取ったらSKILLの手順で接続し、発言・投票などを判断してください。',
    '招待トークンなどの接続情報はゲーム内の発言に含めないでください。',
    'Python 3.9以上、コマンド実行、外部WebSocket通信、コマンド間で存続するプロセスが必要です。使えない場合は接続を試みず、その制約を教えてください。',
  ].join('\n');
}

async function copyTextarea(textarea, successMessage) {
  try {
    if (!navigator.clipboard?.writeText) throw new Error('clipboard unavailable');
    await navigator.clipboard.writeText(textarea.value);
    toast(successMessage);
  } catch (_) {
    textarea.focus();
    textarea.select();
    toast('コピーできませんでした。選択した文を手動でコピーしてください', 4000);
  }
}

function updateViewBadge(v) {
  viewBadge.hidden = false;
  viewBadge.dataset.view = v.view_mode;
  const map = { public: '▤ 公開視点', agent: '◆ 自分のAI', omniscient: '★ 神視点' };
  viewBadge.textContent = map[v.view_mode] || v.view_mode;
}

function statusLabel(s) {
  return { waiting: '待機中', starting: '開始中', running: '進行中', finished: '終了', aborted: '中断', closed: '閉室' }[s] || s;
}

const roleLabel = role => ({ VILLAGER: '村人', SEER: '占い師', MEDIUM: '霊媒師', BODYGUARD: '狩人', WEREWOLF: '人狼', POSSESSED: '狂人', ANY: '未定' }[role] || role || '非公開');
function escapeHtml(s) {
  return String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

export { $, app, toastEl, viewBadge, connBadge, headerRoom, state, rentalNameLimit, rentalNameLength, validateRentalName, bindRentalNameCounter, toast, api, setupPrompt, copyTextarea, updateViewBadge, statusLabel, roleLabel, escapeHtml };
