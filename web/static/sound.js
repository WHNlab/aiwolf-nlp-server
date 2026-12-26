const tones = { execute:[220,330], attack:[660,880], finish:[392,494,587,784], seat:[440], advice:[523] };

// 追放・夜明けは受信時ではなく画面に出た時に鳴らし、音で先の展開を漏らさない。
export const eventCue = (e, quietSeq = 0) => ['execute','attack'].includes(e?.type) && e.seq > quietSeq ? e.type : '';

export function cues(before, after, silent) {
  if (silent || !before) return [];
  const list = [];
  if (after.status === 'waiting' && after.participants > before.participants) list.push('seat');
  if (after.status === 'finished' && before.status !== 'finished') list.push('finish');
  return list;
}

export function soundEngine(host) {
  let ctx, muted = false;
  try { muted = host.localStorage.getItem('wolf-muted') === '1'; } catch {}
  return {
    get muted() { return muted; },
    toggle() {
      muted = !muted;
      try { host.localStorage.setItem('wolf-muted', muted ? '1' : '0'); } catch {}
    },
    unlock() {
      try {
        ctx ??= new host.AudioContext();
        if (ctx.state === 'suspended') ctx.resume().catch(() => {});
      } catch {}
    },
    play(name) {
      if (!ctx || muted || host.document?.hidden || ctx.state !== 'running') return;
      tones[name]?.forEach((hz,i) => {
        const osc = ctx.createOscillator(), gain = ctx.createGain();
        const t = ctx.currentTime + i * .12;
        const duration = tones[name].length === 1 ? .12 : .65;
        osc.frequency.value = hz;
        gain.gain.setValueAtTime(.045,t);
        gain.gain.exponentialRampToValueAtTime(.0001,t+duration);
        osc.connect(gain);
        gain.connect(ctx.destination);
        osc.start(t);
        osc.stop(t+duration);
      });
    }
  };
}
let engine;
export const play = name => engine?.play(name);

export function initSound() {
  engine = soundEngine(window);
  for (const type of ['pointerdown','keydown']) document.addEventListener(type, engine.unlock, {once:true});
  const button = document.querySelector('#mute');
  const paint = () => {
    button.setAttribute('aria-pressed', String(engine.muted));
    button.textContent = engine.muted ? '🔇' : '🔊';
  };
  button.onclick = () => { engine.toggle(); paint(); };
  paint();
}
