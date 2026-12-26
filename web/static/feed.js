// ルーム更新の受信（SSEと定期確認）。DOMに触れず、テストで差し替えられるよう実装を引数で受け取る。
export const CONNECTION_LABEL = { live: '接続中', polling: '定期更新中', off: '更新待ち' };

export const reconnectDelay = attempt => Math.min(30000, 1000 * 2 ** attempt);

const CLOSED = 2;

export function createFeed(url, { onSync, onOpen, onDisconnect }, env = globalThis) {
  let es = null;
  let retryTimer = null;
  let attempt = 0;
  let active = true;

  const connect = () => {
    const source = new env.EventSource(url);
    es = source;
    const current = () => active && es === source;
    source.addEventListener('room', () => { if (current()) onSync(); });
    source.onopen = () => {
      if (!current()) return;
      attempt = 0;
      onOpen();
    };
    source.onerror = () => {
      if (!current()) return;
      onDisconnect();
      // 502や404で閉じたEventSourceは自動再接続しないため作り直す。
      if (source.readyState !== CLOSED || retryTimer !== null) return;
      source.close();
      retryTimer = env.setTimeout(() => {
        retryTimer = null;
        connect();
      }, reconnectDelay(attempt++));
      onSync();
    };
  };
  connect();
  // SSEが中継で滞留・切断した場合にも履歴カーソルから追いつく。
  const pollTimer = env.setInterval(onSync, 10000);

  return {
    isOpen: () => active && es.readyState === 1,
    close() {
      active = false;
      es.close();
      env.clearTimeout(retryTimer);
      env.clearInterval(pollTimer);
    },
  };
}
