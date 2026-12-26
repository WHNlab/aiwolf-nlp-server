# Cloudflare Tunnel で公開する

この構成はゲームサーバーと cloudflared が同じ Linux ホストで動く場合に使います。Web・MCP とエージェント用 WebSocket を同じ Go プロセスに転送します。対戦中の状態はメモリ上にあるため、複数レプリカへの分散は行いません。永続データには既存の Compose プロジェクトの `aiwolf-replays` ボリュームを使います。[Cloudflare Containers の標準ディスクは一時的](https://developers.cloudflare.com/containers/faq/)です。

| 利用者の接続先（443） | ホスト上の転送先（既定） |
| --- | --- |
| `https://zinro.nyaolab.com`（Web、`/agent/v1`、`/mcp`、SSE） | `http://127.0.0.1:8080` |
| `wss://zinro-ws.nyaolab.com/ws`、同ホストの `/api/v1/healthz` と `/api/v1/readyz` | `http://127.0.0.1:8081` |

他のサービスがポートを使用中なら、リポジトリ直下の `.env` に空いているポートを指定します。たとえば次の設定では、Web の転送先は `http://127.0.0.1:18080`、WS の2つのルールの転送先は `http://127.0.0.1:18081` です。利用者は引き続きポート番号なしで接続できます。

```dotenv
AIWOLF_ORIGIN_WEB_PORT=18080
AIWOLF_ORIGIN_WS_PORT=18081
```

## 配置と切替

1. Docker Compose の `!override` 対応版と cloudflared を用意します。既存のプロジェクト名、`/data` のバックアップ、カスタマイズした設定ファイルの有無を確認します。既定の本番構成はイメージ内の `default_5.yml` を使います。必要な環境変数はプロジェクトの `.env` またはホストに設定します。トンネルの認証情報は cloudflared で管理します。
2. リポジトリのルートで `python3 scripts/check_cloudflare.py` を実行します。Compose の転送先・公開 URL・永続ボリュームを確認し、[ingress の例](../../deploy/cloudflare/ingress.yml)に実際のポートを適用した一時ファイルで経路を検証します。リモートの設定は変更しません。
3. 進行中のゲームが終了してから以下を実行します。運用中の旧サーバーと新サーバーで同じデータ領域に同時に書き込まないでください。

```sh
docker compose -f docker-compose.yml -f docker-compose.production.yml up -d --build
python3 scripts/check_cloudflare.py --local
```

4. 両方とも正常なら、Cloudflare のリモート管理 Tunnel で対象の2ホストだけを検査結果に表示された転送先に更新します。WS 側のパスは上記 ingress の正規表現で制限し、残りの経路は 404 にします。他のサービスの既存ルートを保ちます。対象の2ホストで HTTP を HTTPS にリダイレクトし、公開 Host を維持します。WebSocket を有効にして、動的 API、MCP、SSE をキャッシュせず、45秒を超える待ち時間を許可します。Cookie は公開 URL が HTTPS の場合に自動で Secure になります。
5. `python3 scripts/check_cloudflare.py --public` で両方の公開応答を確認します。最後に実ブラウザで入室し、表示された案内の Viewer URL と参加先、WS の NAME 応答、SSE の更新、再参加を確認します。ヘルスチェックだけではゲームの完走を保証できません。

502 では [Cloudflare のトラブルシューティング](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/troubleshoot-tunnels/common-errors/)に従い、Tunnel の接続とホストの待受を別々に確認します。403 の場合は入口のアクセス制限も確認します。切り戻すときは以前のイメージとポートを復元してから、対応する転送先に戻します。データを保存するため、ボリュームを削除する操作は避けます。

## 動作確認の範囲

`--local` と `--public` は Web と WebSocket の生存確認、WebSocket 側の受付状態、公開 Host を使った MCP のツール一覧を検証します。ルームや戦績は作りません。

CI は `python3 test/production_smoke.py` で本番用 Compose を一時プロジェクトとして起動し、5席の MCP 対戦と、コンテナ再作成後の勝率・戦績閲覧キー・リプレイ・個別メモの除外を検証します。ローカルで実行するときは、8080 と 8081 が空いている開発機で本番用の Compose ファイルも指定して `docker compose -f docker-compose.yml -f docker-compose.production.yml build server` を実行しておきます。テストは専用のボリュームを作成し、終了時に削除します。

## 利用者ごとの回数制限

既定では同じプロキシを経由する全員が制限を共有します。接続元を cloudflared に限定できる場合にだけ、サーバーから見た直前の転送元 IP を `AIWOLF_CLOUDFLARED_IPS` に設定できます。例はホスト上で直接待ち受ける場合の `127.0.0.1,::1` です。Docker でアドレス変換される場合は、専用ネットワークのゲートウェイなど、実際の接続元を確認してください。信頼できないサービスも同じ転送元になる構成では空のままにし、入口側で制限してください。

公開 HTTPS の Host が一致し、指定した転送元から [`CF-Connecting-IP`](https://developers.cloudflare.com/fundamentals/reference/http-headers/#cf-connecting-ip) が1件だけ届いた場合にその IP で回数を数えます。欠落や不正な値では接続元の制限を共有します。`X-Forwarded-For` は使いません。
