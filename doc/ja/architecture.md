# アーキテクチャについて

[architecture in English](/doc/en/architecture.md)

Web の /agent/v1 と /mcp は [agentsession](agent-api.md) を共有します。席ごとに内部 /ws へ接続し、観戦用のデータを参照せず、その席が受信した情報を保持します。

このドキュメントでは、サーバの内部構成と拡張点について説明します。\
ゲームのルールそのものについては [ゲームロジックの実装について](/doc/ja/logic.md) を参照してください。

## 全体像

サーバは1プロセスにつき1つの設定ファイルで動作します。\
エージェントは WebSocket で接続し、必要な人数が揃った時点でゲームが生成されます。\
1つのプロセスで複数のゲームが並行して進行します。

```mermaid
flowchart LR
    A["エージェント"] -->|"WebSocket /ws"| T["transport"]
    T --> W["matchmaking<br/>待機部屋"]
    W --> M["orchestrator<br/>GameManager"]
    T --> R["room<br/>Manager"]
    R --> G2["logic<br/>Game"]
    B["ブラウザ"] -->|"HTTP /api/v1/rooms, SSE"| T
    M --> G["logic<br/>Game"]
    G --> O["observer<br/>GameObserver"]
    G2 --> O
    O --> S1["service<br/>JSONロガー"]
    O --> S2["service<br/>ゲームロガー"]
    O --> S3["service<br/>リアルタイム配信"]
    O --> S4["service<br/>TTS配信"]
    O --> S5["observer/livestate<br/>REST API・SSE"]
```

## パッケージ構成

| パッケージ | 責務 |
| --- | --- |
| `transport` | WebSocket 接続の受付、HTTP ルータ、REST API、トークン検証、シグナル処理 |
| `orchestrator` | `GameManager`。マッチング成立からゲームの生成・破棄までを担う |
| `matchmaking` | 待機部屋、マッチオプティマイザ、マッチ履歴の解析・縮約 |
| `room` | Web UI用のルーム管理。席・セッション・閲覧権限ごとのイベント投影 |
| `logic` | ゲームロジック。日付進行、各フェーズ、発言の集約と制限 |
| `model` | 設定・パケット・エージェント等のデータ構造 |
| `observer` | ゲームイベントの通知インターフェースと配信の共通実装 |
| `service` | observer の実装。JSON ログ、ゲームログ、リアルタイム配信、TTS 配信 |
| `store` | マッチオプティマイザの状態の永続化 |
| `util` | 認証、文字数カウント、プロフィール生成などの補助関数 |
| `web` | Web UIの静的ファイルの埋め込み（`embed.FS`） |

依存の向きは `transport` → `orchestrator` / `room` → `logic` → `observer` → `model` です。\
`model` は他のどのパッケージにも依存せず、`observer` は `model` のみに依存します。

## ポートの分離

`server.web.enable` が `true` の場合、1つのプロセスが2つのリスナを起動します。

- `server.web_socket` (既定 6667): エージェント用の `/ws` と `/api/v1`（healthz等）。クエリ `room_id` + `seat_token` 付きの接続は待機部屋ではなく `room.Manager` の席に割り当てられます。
- `server.web` (既定 6666): 人間向けの Web UI と `/api/v1/rooms` 系のルーム API。こちらには `/ws` や `/api/v1/games` は公開しません。

ルームのゲームは `matchmaking.GameManager` とは別経路で `room.Manager` が生成します。\
`NAME` 応答後も同じ接続リーダーが待機中の Ping/Pong を処理し、ゲーム開始時には受信チャネルを `Agent` に渡します。待機中に切断した席は未接続へ戻します。\
ゲームイベントは専用の recorder（`room/gameRecorder`、observer実装）を介してルームの履歴に記録され、閲覧者の視点（公開・自分のAI・神視点）でフィルタして SSE で配信します。

公開ルームのクイック参加は `room.Manager` が候補選択から席確保まで直列化します。死亡時点の履歴番号と所有者の視点を席に保持し、SSEと履歴に同じ公開判定を適用します。

## 起動から対戦までの流れ

1. `main.go` が `.env` を読み込みます。開発ビルド (`go run` など、バージョン情報が埋め込まれていない場合) は `./config/.env` を、リリースビルドは `./.env` を参照します。
2. `-c` で指定された設定ファイルを読み込み、環境変数による上書きを適用します。
3. `transport.NewServer` が設定に応じて各 sink (ロガー・ブロードキャスタ) と `GameManager` を構築します。
4. エージェントが `/ws` に接続すると、`NAME` リクエストで名前を取得し、末尾の数字を除いた部分をチーム名として待機部屋に登録します。
5. 必要な人数が揃うと `GameManager` が `logic.Game` を生成し、専用の goroutine で進行させます。
6. ゲームが終了すると登録簿から取り除かれ、接続は切断されます。

`SIGTERM` / `SIGINT` / `SIGHUP` を受信すると新規接続と、ルームの作成・参加・開始の受付を停止します。\
待機部屋とルームの進行中ゲームがすべて終了し（ルームは対戦記録の保存まで）、その後にレンタルAIと HTTP サーバを停止します。\
この間 `GET /api/v1/readyz` は `503` を返します。

## マッチング

- `matching.self_match` が `true` の場合、同じチーム名のエージェントのみでマッチングします。開発時の既定です。
- `false` の場合は異なるチーム名のエージェント同士をマッチングします。
- さらに `matching.is_optimize` が `true` の場合は、チームと役職の組み合わせが均等になるよう事前に対戦表を作成します。進捗は `matching.output_path` に保存され、プロセスを再起動しても続きから実行されます。

対戦表の集計には `-a` (解析モード)、縮約には `-r` / `-s` / `-d` (縮約モード) を使用します。

## ゲームの進行

`logic.Game` は設定された昼セクションと夜セクションのフェーズを順に実行します。\
フェーズの構成は設定ファイルの `logic.day_phases` / `logic.night_phases` で定義され、`talk` / `whisper` / `execution` / `divine` / `guard` / `attack` のアクションに対応します。

トークと囁きの通信方式は、設定の `duration` の有無で分岐します。

- `duration` なし: ターンベース方式 (`logic/communication_turn.go`)
- `duration` あり: グループチャット方式 (`logic/communication_freeform.go`)

いずれの方式でも、発言回数・文字数・スキップ回数の検証は `logic/communication_session.go` に共通化されています。

## observer による出力

`logic` はファイルや HTTP を直接操作せず、`observer.GameObserver` にセマンティックなイベントを通知します。\
CSV 書式やブロードキャストパケットの組み立てといった整形は、すべて sink 側の責務です。

`transport.Server.newObserver` が設定に応じて有効な sink を集め、`observer.NewComposite` で1つにまとめてゲームへ渡します。

| sink | 出力先 | 設定 |
| --- | --- | --- |
| `service.JSONLogger` | サーバとエージェントの通信の JSON ログ | `json_logger` |
| `service.GameLogger` | 従来のゲームサーバと互換のゲームログ | `game_logger` |
| `service.RealtimeBroadcaster` | リアルタイム配信用の JSONL ファイル | `realtime_broadcaster` |
| `service.TTSBroadcaster` | VOICEVOX による音声セグメント | `tts_broadcaster` |
| `observer/livestate.LiveState` | REST API と SSE のための現在状態 | 常に有効 |

出力を追加する場合は `observer.GameObserver` を実装し、`newObserver` に登録します。\
`OnFreeformTalk` はグループチャット方式で `OnTalk` に加えて呼ばれる追加通知です。発言の記録は `OnTalk` で行ってください。
`observer.NoopObserver` を埋め込めば、必要なイベントだけを実装できます。

## 不変性のための型

observer や REST API へ渡す値は、内部状態へ到達できない読み取り専用のビュー型に変換します。

- `model.AgentView` / `model.TalkView`: `Connection` やチャネルを含まないエージェント・発言の表現
- `model.GameSnapshot`: `GameManager` と API が返す値型のスナップショット
- `model.RulesetView` / `model.SettingView`: getter のみのインターフェース。ゲームは自身のコピーを保持するため、開始後に設定が変わることはありません

## 環境変数

`.env` もしくはプロセスの環境変数で以下を指定できます。

| 環境変数 | 用途 |
| --- | --- |
| `SECRET_KEY` | `server.authentication.enable` が `true` の場合のトークン検証の秘密鍵（32バイト以上） |
| `HOST` | `server.web_socket.host` の上書き |
| `PORT` | `server.web_socket.port` の上書き |
| `PUBLIC_WS_URL` | `server.web_socket.public_url` の上書き |
| `WEB_HOST` | `server.web.host` の上書き |
| `WEB_PORT` | `server.web.port` の上書き |
| `OPENAI_API_KEY` | レンタルAIが使う API キー（未設定ならレンタルは無効） |
| `AIWOLF_RENTAL_DAILY_USD` | レンタルAIの1日の予算上限（USD、未設定・0ならレンタルは無効） |
| `AIWOLF_RENTAL_MATCH_USD` | 1試合の予算上限（USD、既定は1日の上限と1.0の小さい方） |
| `AIWOLF_DATA_DIR` | 利用量などの保存先（既定 `data`） |
| `AIWOLF_REPLAY_DIR` | 対戦記録の保存先（既定 `data/room-replays`） |

`HOST` と `PORT` は、設定ファイルを編集せずにコンテナ実行時のみ待ち受けアドレスを変えるためのものです。\
未設定の場合は設定ファイルの値が使われます。

## Docker

`Dockerfile` は CGO 無効の静的バイナリを distroless イメージに配置します。\
`config/*.yml` を同梱しているため、単体でも起動できます。\
イメージは `HOST` / `WEB_HOST` を `0.0.0.0`、`AIWOLF_DATA_DIR` を `/data`、`AIWOLF_REPLAY_DIR` を `/data/room-replays` に設定しています。記録を残すには `/data` にボリュームを割り当ててください。

```bash
docker build -t aiwolf-nlp-server .
docker run --rm -p 6666:6666 -p 6667:6667 -v aiwolf-data:/data aiwolf-nlp-server
```

```bash
docker compose up --build
```

`docker-compose.yml` は `./config` と `./log` をマウントし、`HOST` / `PORT` を環境変数で指定します。\
停止時にゲームの終了を待てるよう `stop_grace_period` を10分にしています。これを超えるゲームは強制終了されます。\
コンテナは作業ディレクトリ `/`、uid 65532 で動くため、設定の `./log/...` はホストの `./log` に出力されます。\
Linuxホストでは起動前に `mkdir -p log && sudo chown -R 65532:65532 log` を実行してください。Dockerが作る `./log` はroot所有となり、書き込めません。\
TTS を使用する場合は `voicevox` サービスのコメントを外し、設定ファイルの `tts_broadcaster.host` に `http://voicevox:50021` を指定してください。\
イメージには ffmpeg が含まれないため、TTS を使用する場合は ffmpeg を含むイメージを別途ビルドする必要があります。

## テスト

`test/` 配下は実際にサーバを起動し、`TestClient` を接続させて1ゲーム分を通す結合テストです。\
設定は `test/config/*.yml` を使用し、ポートは 49152〜65535 の範囲から空きを探して割り当てられます。

```bash
go test -race ./...
```
