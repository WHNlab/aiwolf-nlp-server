// AI人狼バトル！ — 終了試合のイベント履歴を時系列で再生するための純粋関数。
// DOM・通信に触れず、保存済みの Event(seq,type,day,from_idx,to_idx,at) 列から
// 「その時点の部屋表示」と「次イベントまでの間」を計算する。
// 履歴には1イベント時点の部屋進行が保存されないため、day・フェーズ・生死は
// イベント内容から再構成する（recorder.go の記録順序に対応）。

export const REPLAYABLE_STATUS = ['finished', 'aborted', 'closed'];

// 「Over」はターン終了のプロトコル制御語で会話ではないため、表示対象から外す。
// 判定はテキスト完全一致のみ（プロトコル処理や履歴データそのものは変えない）。
export function isHiddenControlEvent(e) {
  return !!e && (e.type === 'talk' || e.type === 'whisper') && e.text === 'Over';
}

// 表示用タイムライン。seq 順に安定化し、制御語イベントを取り除く。
export function visibleTimeline(events) {
  return (Array.isArray(events) ? events.slice() : [])
    .filter(e => e && !isHiddenControlEvent(e))
    .sort((a, b) => (a.seq || 0) - (b.seq || 0));
}

// 推理中は非公開の行動を再生バー・場面ジャンプ・効果音にも反映しない。
const publicKinds = new Set(['game_start','talk','day','execute','attack']);

export function replayTimeline(timeline, god) {
  if (god) return timeline;
  const end = timeline.findLast(e => e.type === 'game_end' || e.type === 'result');
  return timeline.filter(e => publicKinds.has(e.type) || e === end);
}

// 再生位置は件数ではなく最後に表示した seq で引き継ぐ。終了や死亡で視点が広がると
// 過去の囁きなどが途中に挿入され、件数では既読の場面へ戻ってしまう。
export function carryPosition(prevTimeline, pos, timeline) {
  const lastSeq = pos > 0 ? prevTimeline?.[Math.min(pos, prevTimeline.length) - 1]?.seq ?? 0 : 0;
  return timeline.filter(e => e.seq <= lastSeq).length;
}

// 試合途中から開いた場合は、席の生死や日付と揃うよう末尾から始める。終了試合は最初から再生する。
export function resumePosition(prevTimeline, pos, timeline, status) {
  if (!prevTimeline?.length && !REPLAYABLE_STATUS.includes(status)) return timeline.length;
  return carryPosition(prevTimeline, pos, timeline);
}

// 画面を開いたまま試合が終わったか。この場合は結果を即表示し、再生は手動にする。
export function endedWhileWatching(prevStatus, status) {
  return !REPLAYABLE_STATUS.includes(prevStatus) && REPLAYABLE_STATUS.includes(status);
}

// イベント適用直後の公開フェーズ。vote までは議論中、execute 以降は昼の結果発表。
export function phaseAfterEvent(e) {
  switch (e?.type) {
    case 'vote': return 'day_vote';
    case 'execute':
    case 'medium_result': return 'day_result';
    case 'whisper':
    case 'attack_vote':
    case 'divine_result':
    case 'guard':
    case 'attack': return 'night';
    case 'result':
    case 'game_end': return 'finished';
    case 'talk':
    case 'day':
    case 'game_start': return 'day_discussion';
    default: return null; // owner_advice / owner_note など：フェーズ不変
  }
}

// 指定位置までイベントを適用した部屋表示を合成する。
// revealResult=false の間は役職・勝敗・終了ステータスを隠し、再生中の見た目を
// 実況と同じ「進行中」に揃える。
export function projectRoom(room, timeline, upto, { revealResult = false } = {}) {
  const events = Array.isArray(timeline) ? timeline : [];
  const n = Math.max(0, Math.min(upto, events.length));
  const view = { ...room, seats: (room?.seats || []).map(s => ({ ...s })) };
  view.progress = { ...(room?.progress || {}) };
  const byIdx = new Map(view.seats.map(s => [s.agent_idx, s]));
  // 終了後の部屋データは「最終状態」なので、再生中は生死と日付を最初から積み直す。
  for (const seat of view.seats) {
    seat.alive = true;
    seat.expression = '';
  }
  let day = 0;
  let phase = 'starting';
  for (let i = 0; i < n; i++) {
    const e = events[i];
    if (typeof e.day === 'number') day = e.day;
    if (e.type === 'talk' && byIdx.has(e.from_idx)) byIdx.get(e.from_idx).expression = e.expression || '';
    const next = phaseAfterEvent(e);
    if (next) phase = next;
    if ((e.type === 'execute' || e.type === 'attack') && e.to_idx != null) {
      const guarded = e.type === 'attack' && e.guarded === true;
      const seat = byIdx.get(e.to_idx);
      if (seat && !guarded) seat.alive = false;
    }
  }
  if (day != null) view.day = day;
  view.progress.phase = phase;
  view.progress.active_public_turn = null;
  view.status = revealResult ? room.status : 'running';
  if (!revealResult) {
    for (const seat of view.seats) {
      if (!seat.is_mine) seat.role = '非公開';
    }
  }
  return view;
}

// upto イベント適用後のフェーズだけを返す軽量版（projectRoom と同じ規則）。
export function phaseAt(timeline, upto) {
  const events = Array.isArray(timeline) ? timeline : [];
  const n = Math.max(0, Math.min(upto, events.length));
  let phase = 'starting';
  for (let i = 0; i < n; i++) {
    const next = phaseAfterEvent(events[i]);
    if (next) phase = next;
  }
  return phase;
}

// ステージのフェーズバナーに出す短い進行ラベル。
export function bannerText(e, day) {
  switch (e?.type) {
    case 'game_start': return 'ゲーム開始';
    case 'day': return `${day}日目のはじまり`;
    case 'vote': return '昼・投票';
    case 'execute': return '処刑の発表';
    case 'whisper':
    case 'attack_vote':
    case 'divine_result':
    case 'guard':
    case 'attack': return '夜';
    case 'result':
    case 'game_end': return 'ゲーム終了';
    default: return '';
  }
}

// 1イベントずつ順に再生するときの、イベント表示「前」の待ち時間(ms)。
// 実際の時刻差を圧縮しつつ、フェーズの境目では説得力のある間を取る。
export function replayDelayFor(prev, e, phaseChanged, speed = 1) {
  const s = speed > 0 ? speed : 1;
  let ms;
  if (!prev) {
    ms = 600;
  } else {
    const gap = Date.parse(e?.at || '') - Date.parse(prev?.at || '');
    if (!Number.isFinite(gap) || gap < 0) ms = 800;
    else if (gap < 400) ms = 300 + gap * 0.4;
    else ms = Math.min(2600, 550 + gap * 0.3);
  }
  if (phaseChanged) ms = Math.max(ms, 950);
  return Math.max(120, Math.round(ms / s));
}

// 推理中は許可した種類だけを渡す。護衛が成功した夜も公開上は犠牲なし。
export function replayFrame(room, timeline, pos, god, complete = timeline) {
  const events = timeline.slice(0,pos);
  if (pos >= timeline.length) return { room, events:complete };
  const view = projectRoom(room,timeline,pos);
  view.replaying = true;
  view.viewer = {...room.viewer, view_mode:god ? 'omniscient' : 'public', can_consult:false, can_switch_perspective:false};
  view.private_agent = null;
  view.abort_reason = view.win_side = undefined;
  view.seats.forEach((seat,i) => {
    seat.role = god ? room.seats[i].role : '';
    seat.rental_error = seat.rental_state = seat.substitute = '';
  });
  if (god) return {room:view, events};
  const visible = events.filter(e => publicKinds.has(e.type))
    .map(e => e.type === 'attack' && e.guarded ? {type:'attack', day:e.day, seq:e.seq, text:'襲撃なし'} : e);
  if (view.progress.phase === 'finished') view.progress.phase = 'day_result';
  return {room:view, events:visible};
}

export function scenes(timeline) {
  const seen = new Map();
  timeline.forEach((e,i) => {
    const phase = phaseAfterEvent(e);
    const name = e.type === 'day' ? '朝' : ['vote','execute'].includes(e.type) ? '投票・追放' : phase === 'night' ? '夜' : '';
    const label = Number(e.day) + '日目 · ' + name;
    if (name && !seen.has(label)) seen.set(label,i+1);
  });
  seen.set('決着',timeline.length);
  return [...seen];
}

export const newerCount = (events,pinned) => events.filter(e => e.seq > pinned.seq && e.type === pinned.type).length;

export function outcome(room, role) {
  if (room.status !== 'finished' || !['VILLAGER','WEREWOLF'].includes(room.win_side)) return '勝敗なし';
  const team = ['WEREWOLF','POSSESSED'].includes(role) ? 'WEREWOLF' : 'VILLAGER';
  return team === room.win_side ? '勝利' : '敗北';
}
