# 設定ファイルについて

[config in English](/doc/en/config.md)

## 環境変数ファイル (.env)

リリースされたバイナリを実行する場合は `./.env` を、リポジトリから直接実行する場合は `./config/.env` を読み込みます。

- `SECRET_KEY`: 設定ファイルの `server.authentication.enable` が `true` の場合にトークン検証時の秘密鍵（32バイト以上）
- `OPENAI_API_KEY`: レンタルAIが使う OpenAI API キー。未設定ならレンタルAIは無効
- `AIWOLF_RENTAL_DAILY_USD`: レンタルAIの1日の予算上限（USD）。レンタルAIを使う場合は必須で、未設定または0なら無効
- `AIWOLF_RENTAL_MATCH_USD`: 1試合の予算上限（USD）。未設定なら日次上限と1.0の小さい方。日次上限を超える値はその上限に合わせます。0を含む0.004未満や不正な値を設定すると受付を停止します。
- `AIWOLF_DATA_DIR`: レンタルAIの利用量などの保存先（既定 `data`、Docker イメージでは `/data`）
- `AIWOLF_REPLAY_DIR`: 対戦記録の保存先（既定 `data/room-replays`、Docker イメージでは `/data/room-replays`）
- `AIWOLF_CLOUDFLARED_IPS`: [Cloudflare Tunnel](cloudflare.md) 専用の信頼する直前の転送元 IP。カンマ区切りで指定し、既定は空。HTTPS の公開 Web URL と一致するホストの回数制限にだけ使います。
- `AIWOLF_ORIGIN_WEB_PORT` と `AIWOLF_ORIGIN_WS_PORT` は本番用 Compose 専用です。リポジトリ直下の `.env` で、ホストのループバックに割り当てるポート（既定は順に8080、8081）を変更できます。公開 URL とコンテナ内のポートは変わりません。

### 設定の上書き

コンテナ実行など、設定ファイルを編集せずに待ち受けアドレスを変更したい場合は、以下の環境変数が利用できます。\
未設定の場合は設定ファイルの値が使われます。

- `HOST`: `server.web_socket.host` の上書き
- `PORT`: `server.web_socket.port` の上書き
- `WEB_HOST`: `server.web.host` の上書き
- `WEB_PORT`: `server.web.port` の上書き
- `PUBLIC_WEB_URL` は `server.web.public_url` を上書きします。
- `PUBLIC_WS_URL`: `server.web_socket.public_url` の上書き

## server (サーバ設定)

起動時に設定を検証し、未知のキーや不正な値がある場合は起動しません。

- `allowed_origins`: 同一ホスト以外でブラウザからの接続と読み取りを許す Origin の一覧（`scheme://host[:port]`。`*` は指定できません）。既定は空。詳細は [REST API について](/doc/ja/api.md) を参照してください。

待受ポートを確保できない場合や、稼働中に一方の待受が停止した場合は、進行中のゲームの終了を待って0以外の終了コードで終了します。

### web_socket (WebSocketの設定)

- `host`: WebSocketサーバのホスト名
  同一マシン内で接続する場合は `127.0.0.1` を指定してください。
  ローカル内のマシンや外部から接続する場合は `0.0.0.0` を指定してください。
- `port`: WebSocketサーバのポート番号（エージェント接続用。既定は 6667）
- `public_url`: 招待で案内する公開WebSocket URL。例: `wss://zinro-ws.nyaolab.com/ws`。クエリ・認証情報を含めないでください。空欄ならWebのホスト名と内部WSポートからローカル用URLを生成します。TLS終端や別ドメインの運用では明示設定してください。

### web (Web UIの設定)

人間がブラウザから部屋の作成・観戦・自分のAIへの助言を行うためのHTTPサーバです。

- `enable`: Web UIを有効にするかどうか。配布設定では `true`。
- `host`: Web UIサーバのホスト名。`web_socket.host` と同じ運用にしてください。
- `port`: Web UIサーバのポート番号（既定は 6666）
- `public_url` は [AI 参加案内](agent-api.md) に使う公開オリジンです（例 `https://game.example.org`）。未設定時はリクエストの TLS と Host を使用します。TLS 終端時は明示設定し、MCP に同じ Host を転送してください。
- `secure_cookie`: セッションCookieに常に `Secure` を付けるかどうか（既定は `false`）。TLS 接続または `public_url` が HTTPS の場合は自動で `Secure` になります。公開 URL が未設定のまま TLS をプロキシで終端する場合は `true` にしてください。`true` のまま平文HTTPで開くとブラウザがCookieを保存せず、席の操作ができません。`X-Forwarded-Proto` は参照しません。

Web UIを有効にすると、エージェント用WebSocket側の `/api/v1/games` 系エンドポイントは公開されません。
観戦にはWeb側のルームAPI（`GET /api/v1/rooms/...`）を使います。
同じ理由で `/realtime` と `/tts` も公開されません。

### authentication (認証の設定)

- `enable`: トークンによる接続認証を有効にするかどうか
  基本的には `false` で問題ありません。
  `true` の場合、環境変数 `SECRET_KEY` が未設定または32バイト未満だと起動に失敗します。`room_id` 付きのルーム接続は席トークンで認証します。

### timeout (タイムアウトの設定)

- `action`: エージェントのアクションのタイムアウト時間
- `response`: エージェントのヘルスチェックのタイムアウト時間
- `acceptable`: サーバ側での猶予時間

- `max_continue_error_ratio`: ゲームを継続するエラーエージェントの最大割合（0以上1以下）。人数との積を切り上げた値（最低1）に達すると打ち切ります

## game (ゲーム設定)

- `agent_count`: 1ゲームあたりのエージェント数
  5人ゲームの場合は `5`、7人ゲームの場合は `7`、9人ゲームの場合は `9`、13人ゲームの場合は `13` を指定してください。
- `max_day`: ゲーム内の最大日数 制限無しの場合は-1
- `vote_visibility`: 投票の結果を公開するかどうか。`false` の場合、Web ルームでは投票先を試合の終了まで誰にも表示しません。

### talk (トークフェーズの設定)

- `duration`: グループチャット方式のフェーズ全体の制限時間
  この項目が設定されている場合、ターンベース方式ではなくグループチャット方式で通信が行われます。
  設定されていない場合は従来のターンベース方式で通信が行われます。

#### max_count (発言回数の設定)

- `per_agent`: 1回のトーク/囁きフェーズあたりの1エージェントの最大発言回数
- `per_day`: 1フェーズで全員に順番に発言を求める周回数の上限（ターンベース方式のみ使用。グループチャット方式では使わない）

#### max_length (発言の文字数制限の設定)

- `count_in_word`: 単語数でカウントするかどうか
- `count_spaces`: 文字数でカウントする際に空白を含めるかどうか
- `per_talk`: 1回のトークあたりの最大文字数 制限無しの場合は-1
- `mention_length`: 1回のトークあたりのメンションを含む場合の追加文字数 無効の場合は-1

`per_talk` `mention_length` `per_agent` `base_length` は省略すると-1（無制限・無効）になります。
- `per_agent`: 1回のトーク/囁きフェーズあたりの1エージェントの最大文字数 制限無しの場合は-1
- `base_length`: 1回のトーク/囁きフェーズあたりの1エージェントの最大文字数に含まない最低文字数 制限無しの場合は-1

- `max_skip`: 1回のトーク/囁きフェーズあたりの1エージェントの最大スキップ回数

### whisper (囁きフェーズの設定)

Webでは人数だけを差し替えて5人・7人・9人・13人のルームを作るため、5人用の配布設定にも `whisper.max_count` を指定しています（5人村は人狼が1人なので囁きは発生しません）。

[talk (トークフェーズの設定)](#talk-トークフェーズの設定)と同様です。

### vote (追放フェーズの設定)

- `max_count`: 1位タイの場合の最大再投票回数（1以上）
- `allow_self_vote`: 自己投票を許可するか

### attack_vote (襲撃フェーズの設定)

- `max_count`: 1位タイの場合の最大再投票回数（1以上）
- `allow_self_vote`: 自己投票を許可するか
- `allow_no_target`: 襲撃なしの日を許可するか

## logic (ロジックの設定)

### day_phases (昼セクションのフェーズの設定)

- `name`: 内部的なセクションの名前
- `actions`: 実行するフェーズ
- `only_day`: 特定の日のみに実行する場合の日付 なしの場合はキーごと削除
- `except_day`: 特定の日のみ実行しない場合の日付 なしの場合はキーごと削除

### night_phase (夜セクションのフェーズの設定)

[day_phases (昼セクションのフェーズの設定)](#day_phases-昼セクションのフェーズの設定)と同様です。

### roles (役職の人数の設定)

人数をキーとした以下の構造体
すべての人数を足した数がキーの人数と一致する必要があります。

- `WEREWOLF`: 人狼の人数
- `POSSESSED`: 狂人の人数
- `SEER`: 占い師の人数
- `BODYGUARD`: 騎士の人数
- `VILLAGER`: 村人の人数
- `MEDIUM`: 霊媒師の人数

## matching (マッチングの設定)

- `self_match`: 同じチーム名のエージェント同士のみをマッチングさせるかどうか
  基本的には `true` で問題ありません。
- `is_optimize`: 最適化した組み合わせマッチングを有効にするかどうか (`self_match` が `false` の場合に限る)
  基本的には `false` で問題ありません。
- `team_count`: 参加するチーム数 (`is_optimize` が `true` の場合に限る)
  役職数の合計より少ない場合、サーバは起動しません。
- `game_count`: 全体のゲーム数 (`is_optimize` が `true` の場合に限る)
  1以上を指定してください。0以下の場合、サーバは起動しません。
- `output_path`: マッチ履歴の出力ファイル (`is_optimize` が `true` の場合に限る)
  既存の履歴の `team_count`・`game_count`・`infinite_loop`・役職構成が現在の設定と一致しない場合、サーバは起動しません。人数や設定ごとに別のパスを指定してください。
- `infinite_loop`: 組み合わせマッチングがすべて終了した場合に全体のゲーム数分のゲームを追加するかどうか (`is_optimize` が `true` の場合に限る)
  基本的には `false` で問題ありません。

## custom_profile (カスタムプロフィールの設定)

- `enable`: カスタムプロフィールを有効にするかどうか
  基本的には `true` で問題ありません。
- `profile_encoding`: カスタムプロフィールのうち、エンコードされる項目
  キーが各プロフィールの項目名、値がエージェントに送信される際のラベルです。ここに記載されていない項目は送信されません。

### profiles (各エージェントのカスタムプロフィール)

- `name`: エージェントの名前
- `avatar_url`: エージェントのアバター画像のURL
- `voice_id`: TTSブロードキャスターで使用するVOICEVOXの話者ID
- `age`: エージェントの年齢 (オプション)
- `gender`: エージェントの性別 (オプション)
- `personality`: エージェントの性格 (オプション)

`age` `gender` `personality` は `profile_encoding` のキーに対応する項目の例です。\
`profile_encoding` に追加すれば、任意の項目を定義できます。


## ログファイル名の共通規則

`json_logger`、`game_logger`、`realtime_broadcaster` の `filename` は次の規則で実際のファイル名になります。

- `{game_id}`、`{timestamp}`、`{teams}` に入る値の `/`、`\`、制御文字、`..` は `_` に置き換えます。出力先ディレクトリの外を指す名前になる場合は、ゲームIDをファイル名にします。
- 拡張子を含めて255バイトに収まるよう、主にチーム名の部分を切り詰めます。
- 同じ名前のファイルが既にある場合は上書きせず、末尾に `_{game_id}` を付けます。配布している設定ファイルは `filename` に `{game_id}` を含みます。

JSONログとゲームログの保存に失敗した場合はゲームIDとパスをエラーログに出します。ゲーム終了時は再試行した後、OSの一時ディレクトリ (`aiwolf-log-recovery-*`) に退避し、退避先をエラーログに出します。退避にも失敗した場合は本文をエラーログに出します。リアルタイムブロードキャストログの終了時の保存も同様です。

## json_logger (JSONロガーの設定)

- `enable`: JSONログの出力を有効にするかどうか
- `output_dir`: JSONログの出力先ディレクトリ
- `filename`: JSONログのファイル名
  拡張子は不要です。`{game_id}` でゲームIDが置換されます。`{timestamp}` でタイムスタンプが置換されます。`{teams}` でチーム名が置換されます。

## game_logger (ゲームロガーの設定)

- `enable`: ゲームログの出力を有効にするかどうか
- `output_dir`: ゲームログの出力先ディレクトリ
- `filename`: ゲームログのファイル名
  拡張子は不要です。`{game_id}` でゲームIDが置換されます。`{timestamp}` でタイムスタンプが置換されます。`{teams}` でチーム名が置換されます。

> [!NOTE]
> json_loggerはサーバと各エージェントの通信をJSON形式で記録するのに対して、game_loggerはゲームの進行を記録します。\
> game_loggerは従来のゲームサーバ([aiwolfdial/AIWolfNLPServer](https://github.com/aiwolfdial/AIWolfNLPServer))と互換性があります。予選時に提出する必要があるログはgame_loggerのログです。

ゲームログは1行1レコードで、列をコンマで区切ります (引用符は使いません)。行と列が崩れないように、発言や名前などの値に含まれる半角コンマ `,` は全角コンマ `，` に、改行 (CR/LF、U+2028、U+2029) などの制御文字は半角空白に置き換えて記録します。

## realtime_broadcaster (リアルタイムブロードキャスターの設定)

- `enable`: リアルタイムブロードキャスターを有効にするかどうか
- `delay`: パケット送信の遅延時間 (TTSブロードキャスターのラグ調整用)
  発生順を保ったまま、この時間だけ遅らせてファイルと `games.json` に書き出します。`0` なら即時に書き出します。サーバを停止するときは、保留中のパケットを直ちに書き出します。
- `output_dir`: リアルタイムブロードキャストログの出力先ディレクトリ
  このディレクトリ内のファイルはすべて公開されるため注意してください。
- `filename`: リアルタイムブロードキャストログのファイル名
  拡張子は不要です。`{game_id}` でゲームIDが置換されます。`{timestamp}` でタイムスタンプが置換されます。`{teams}` でチーム名が置換されます。

`games.json` に載るのは配信中のゲームだけで、終了したゲーム (遅延中のパケットを書き終えたもの) は外します。出力先を初期化できない場合、サーバは起動に失敗します。

> [!NOTE]
> リアルタイムブロードキャスターは、ゲームの進行をリアルタイムで配信するための機能です。\
> [aiwolfdial.github.io/aiwolf-nlp-viewer/realtime](https://aiwolfdial.github.io/aiwolf-nlp-viewer/realtime) で確認できます。\
> `server.web.enable` が `true` の場合、ファイルは出力しますが `/realtime` では配信しません。

## tts_broadcaster (TTSブロードキャスターの設定)

> [!NOTE]
> TTSブロードキャスターは、ゲーム内の発言を音声で再生するための機能です。\
> [VOICEVOX/voicevox_engine](https://github.com/VOICEVOX/voicevox_engine)を使用することで、音声合成を行います。

VOICEVOXが提供するDocker イメージを使用することを推奨します。\
`docker run --rm -p '127.0.0.1:50021:50021' voicevox/voicevox_engine:cpu-latest`

ゲームサーバ起動中はVOICEVOX のサーバが常に起動状態である必要があります。

音声化するのは昼の会話 (`talk`) とゲームの開始・終了の案内だけです。`/tts` は進行中でも聞けるため、囁きは音声化しません。

発言はゲームごとの待ち行列 (最大256件) に積み、1件ずつ発言順に合成します。ゲームは音声の合成や再生を待たずに進むため、配信はゲームの進行より遅れることがあります。待ち行列が満杯の間の発言は音声化せず、警告ログを出します。ゲーム終了時に残っている発言は合成してから終了します。サーバを停止するときも合成の完了を待ちますが、30秒を超えた分は打ち切ります。

最後の発言を合成した後、プレイリストに `#EXT-X-ENDLIST` を付けて終端します。セグメントは、再生時間の合計に1分を加えた時間が経つと削除します。サーバ停止までに削除しなかった分は、次回の起動時に削除します。起動時の削除に失敗した場合、サーバは起動に失敗します。

- `enable`: TTSブロードキャスターを有効にするかどうか
- `async`: 互換性のために残している設定で、値は使いません。音声合成は常にゲームの進行と非同期に行います。
- `target_duration`: 1セグメントの長さ
- `segment_dir`: セグメントの出力ディレクトリ
  このディレクトリ内のファイルはすべて公開されるため注意してください。
- `temp_dir`: 一時ファイルの出力ディレクトリ
  空白の場合はOS依存の一時ディレクトリを使用します。
- `host`: VOICEVOXサーバのホスト名
- `timeout`: 1発言あたりのタイムアウト時間。VOICEVOXの生成と、ffmpeg・ffprobeによる変換のそれぞれに適用します。
- `ffmpeg_path`: ffmpegのパス
- `ffprobe_path`: ffprobeのパス
- `convert_args`: 生成した音声がセグメント長を満たさない場合にセグメントを生成するための引数
- `duration_args`: 生成した音声の長さを取得するための引数
- `pre_convert_args`: 生成した音声がセグメント長を超える場合に事前変換を行うための引数
- `split_args`: 事前変換した音声をセグメントに分割するための引数
