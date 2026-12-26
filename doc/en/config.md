# About the Configuration File

[config in Japanese](/doc/ja/config.md)

## Environment Variable File (.env)

When running a released binary, `./.env` is loaded; when running directly from the repository, `./config/.env` is loaded.

- `SECRET_KEY`: The secret key used for token verification when `server.authentication.enable` is set to `true` in the configuration file (at least 32 bytes).
- `OPENAI_API_KEY`: OpenAI API key used by the rental AI. Rental AI is disabled when unset.
- `AIWOLF_RENTAL_DAILY_USD`: Daily budget cap (USD) for the rental AI. Required to use rental AI; it is disabled when unset or 0.
- `AIWOLF_RENTAL_MATCH_USD`: Budget cap (USD) per match. Defaults to the smaller of the daily cap and 1.0. The daily cap is the upper bound. Invalid values and values below 0.004, including zero, disable rentals.
- `AIWOLF_DATA_DIR`: Where rental AI usage and related data are stored (default `data`; `/data` in the Docker image).
- `AIWOLF_REPLAY_DIR`: Where match replays are stored (default `data/room-replays`; `/data/room-replays` in the Docker image).
- `AIWOLF_CLOUDFLARED_IPS`: Comma-separated IP addresses of trusted direct peers dedicated to [Cloudflare Tunnel](cloudflare.md). Empty by default. Applies only to rate limits for the configured public HTTPS Web host.
- Production Compose reads `AIWOLF_ORIGIN_WEB_PORT` and `AIWOLF_ORIGIN_WS_PORT` from the repository root `.env`. These change only the host loopback bindings (8080 and 8081 by default). The public URLs and container ports stay the same.

### Overriding the Configuration

If you want to change the listening address without editing the configuration file, such as when running in a container, the following environment variables are available.
When they are not set, the values from the configuration file are used.

- `HOST`: Overrides `server.web_socket.host`.
- `PORT`: Overrides `server.web_socket.port`.
- `WEB_HOST`: Overrides `server.web.host`.
- `WEB_PORT`: Overrides `server.web.port`.
- `PUBLIC_WEB_URL` overrides `server.web.public_url`.
- `PUBLIC_WS_URL`: Overrides `server.web_socket.public_url`.

## server (Server Settings)

The configuration is validated at startup; the server does not start if there are unknown keys or invalid values.

- `allowed_origins`: Origins other than the same host that may connect and read from a browser (`scheme://host[:port]`; `*` is not allowed). Empty by default. See [About the REST API](/doc/en/api.md).

If a port cannot be bound, or one listener stops while running, the server waits for games in progress and exits with a non-zero status.

### web_socket (WebSocket Settings)

- `host`: The hostname of the WebSocket server.
  For connecting within the same machine, set it to `127.0.0.1`.
  For connecting from a local or external machine, set it to `0.0.0.0`.
- `port`: The port number for the WebSocket server (for agent connections; the default is 6667).
- `public_url`: Public WebSocket URL used in invitations, e.g. `wss://zinro-ws.nyaolab.com/ws`, without query parameters or credentials. When empty, a local URL is derived from the web request hostname and internal WS port. Set it explicitly with TLS termination or separate domains.

### web (Web UI Settings)

An HTTP server that lets humans create rooms, watch games, and advise their own AI from a browser.

- `enable`: Whether to enable the Web UI. The distributed configurations set this to `true`.
- `host`: The hostname of the Web UI server. Operate it the same way as `web_socket.host`.
- `port`: The port number of the Web UI server (the default is 6666).
- `public_url` sets the public origin for [agent invitations](agent-api.md), e.g. `https://game.example.org`. Defaults to request TLS and Host. Set it explicitly at TLS termination and forward the same Host to MCP.
- `secure_cookie`: Whether to always mark the session cookie `Secure` (default `false`). Direct TLS connections and HTTPS `public_url` settings automatically enable `Secure`. Set this option to `true` if a proxy terminates TLS and the public URL is unset. With `true`, browsers will not keep the cookie over plain HTTP, so seat operations fail. `X-Forwarded-Proto` is not consulted.

When the Web UI is enabled, the `/api/v1/games` endpoints on the agent WebSocket server are not published.
Use the room APIs on the web side (`GET /api/v1/rooms/...`) to watch games.
For the same reason, `/realtime` and `/tts` are not published either.

### authentication (Authentication Settings)

- `enable`: Whether to enable connection authentication via tokens.
  Typically, it should be set to `false`.
  When `true`, startup fails if the `SECRET_KEY` environment variable is unset or shorter than 32 bytes. Room connections with `room_id` are authenticated by the seat token.

### timeout (Timeout Settings)

- `action`: Timeout duration for agent actions.
- `response`: Timeout duration for agent health checks.
- `acceptable`: Grace period on the server side.

- `max_continue_error_ratio`: The maximum ratio of error agents that can continue in the game (0 to 1). The game is aborted when the count reaches the player count times this ratio, rounded up (at least 1).

## game (Game Settings)

- `agent_count`: The number of agents per game.
  For a 5-player game, set it to `5`, for a 7-player game, set it to `7`, for a 9-player game, set it to `9`, and for a 13-player game, set it to `13`.
- `max_day`: The maximum number of days in the game. If there is no limit, set it to `-1`.
- `vote_visibility`: Whether to reveal the results of votes. When `false`, Web rooms show vote targets to nobody until the game ends.

### talk (Talk Phase Settings)

- `duration`: The total time limit for the group chat (freeform) communication phase.
  When this is set, communication uses the group chat mode instead of the turn-based mode.
  When not set, the traditional turn-based mode is used.

#### max_count (Max Speaking Count Settings)

- `per_agent`: The maximum number of times a single agent can speak per talk/whisper phase.
- `per_day`: The maximum number of rounds in which every agent is asked to speak in turn within one phase. (Used only in turn-based mode; not used in group chat mode.)

#### max_length (Speech Length Limit Settings)

- `count_in_word`: Whether to count by the number of words.
- `count_spaces`: Whether to include spaces when counting characters.
- `per_talk`: The maximum number of characters per speech. If there is no limit, set it to `-1`.
- `mention_length`: Additional characters when including mentions in a speech. Set to -1 to disable.

When omitted, `per_talk`, `mention_length`, `per_agent`, and `base_length` default to -1 (unlimited or disabled).
- `per_agent`: The maximum number of characters a single agent can speak per talk/whisper phase. If there is no limit, set it to `-1`.
- `base_length`: The minimum number of characters not included in the per-phase character limit for a single agent. If there is no limit, set it to `-1`.

- `max_skip`: The maximum number of skips a single agent can have per talk/whisper phase.

### whisper (Whisper Phase Settings)

The Web UI creates 5, 7, 9, or 13 player rooms by changing only the player count, so the distributed 5-player configs also set `whisper.max_count` (a 5-player game has one werewolf, so no whisper takes place).

Same as the [talk (Talk Phase Settings)](#talk-talk-phase-settings).

### vote (Voting Phase Settings)

- `max_count`: The maximum number of re-votes allowed when there is a tie for 1st place (at least 1).
- `allow_self_vote`: Whether to allow self-voting.

### attack_vote (Attack Phase Settings)

- `max_count`: The maximum number of re-votes allowed when there is a tie for 1st place (at least 1).
- `allow_self_vote`: Whether to allow self-voting.
- `allow_no_target`: Whether to allow a day without an attack.

## logic (Logic Settings)

### day_phases (Day Phase Settings)

- `name`: The internal name of the section.
- `actions`: The phases to be executed.
- `only_day`: The specific days on which to execute the phase. If there are none, delete the key.
- `except_day`: The specific days on which not to execute the phase. If there are none, delete the key.

### night_phase (Night Phase Settings)

Same as [day_phases (Day Phase Settings)](#day_phases-day-phase-settings).

### roles (Role Count Settings)

This is a structure with counts as keys.
The total number of roles should match the sum of all the keys.

- `WEREWOLF`: The number of werewolves.
- `POSSESSED`: The number of possessed (madmen).
- `SEER`: The number of seers.
- `BODYGUARD`: The number of bodyguards.
- `VILLAGER`: The number of villagers.
- `MEDIUM`: The number of mediums.

## matching (Matching Settings)

- `self_match`: Whether to match agents with the same team name only.
  Generally, it should be set to `true`.
- `is_optimize`: Whether to enable optimized matching when `self_match` is `false`.
  Generally, it should be set to `false`.
- `team_count`: The number of participating teams. (Only applies when `is_optimize` is `true`).
  The server refuses to start if this is smaller than the total number of roles.
- `game_count`: The total number of games. (Only applies when `is_optimize` is `true`).
  Must be at least 1; otherwise the server refuses to start.
- `output_path`: The output file path for the match history. (Only applies when `is_optimize` is `true`).
  The server refuses to start if `team_count`, `game_count`, `infinite_loop`, or the role composition in the existing history differs from the current settings. Use a separate path for each configuration.
- `infinite_loop`: Whether to add more games after all combinations of matching have been completed. (Only applies when `is_optimize` is `true`).
  Generally, it should be set to `false`.

## custom_profile (Custom Profile Settings)

- `enable`: Whether to enable custom profiles.
  Generally, it should be set to `true`.
- `profile_encoding`: Items to be encoded in custom profiles.
  The key is the item name in each profile, and the value is the label used when the profile is sent to the agent. Items not listed here are not sent.

### profiles (Custom Profiles for Each Agent)

- `name`: The name of the agent.
- `avatar_url`: The URL of the agent's avatar image.
- `voice_id`: The VOICEVOX speaker ID used by the TTS broadcaster.
- `age`: The age of the agent (optional).
- `gender`: The gender of the agent (optional).
- `personality`: The personality of the agent (optional).

`age`, `gender`, and `personality` are examples of items corresponding to the keys of `profile_encoding`.
Any item can be defined by adding it to `profile_encoding`.


## Common Rules for Log Filenames

The `filename` of `json_logger`, `game_logger`, and `realtime_broadcaster` is turned into the actual filename as follows.

- In the values substituted for `{game_id}`, `{timestamp}`, and `{teams}`, `/`, `\`, control characters, and `..` are replaced with `_`. If the name would point outside the output directory, the game ID is used as the filename.
- Mainly the team-name part is truncated so that the filename, including the extension, fits within 255 bytes.
- An existing file of the same name is not overwritten; `_{game_id}` is appended instead. The distributed configuration files include `{game_id}` in `filename`.

If saving a JSON log or game log fails, the game ID and path are written to the error log. At the end of a game the save is retried, then the data is moved to the OS temporary directory (`aiwolf-log-recovery-*`) and that location is written to the error log. If that also fails, the content itself is written to the error log. The final save of the real-time broadcast log behaves the same way.

## json_logger (JSON Logger Settings)

- `enable`: Whether to enable output of JSON logs.
- `output_dir`: The directory to output JSON logs.
- `filename`: The filename for the JSON logs.
  No extension is needed. `{game_id}` will be replaced with the game ID, `{timestamp}` with the timestamp, and `{teams}` with the team names.

## game_logger (Game Logger Settings)

- `enable`: Whether to enable output of game logs.
- `output_dir`: The directory to output game logs.
- `filename`: The filename for the game logs.
  No extension is needed. `{game_id}` will be replaced with the game ID, `{timestamp}` with the timestamp, and `{teams}` with the team names.

> [!NOTE]
> The json_logger records communication between the server and agents in JSON format, while the game_logger records the progress of the game.\
> The game_logger is compatible with the traditional game server ([aiwolfdial/AIWolfNLPServer](https://github.com/aiwolfdial/AIWolfNLPServer)). The logs to be submitted during the preliminaries are the game_logger logs.

A game log has one record per line with comma-separated columns (no quoting). To keep rows and columns intact, in values such as utterances and names an ASCII comma `,` is recorded as a full-width comma `，`, and control characters including line breaks (CR/LF, U+2028, U+2029) are recorded as spaces.

## realtime_broadcaster (Real-Time Broadcaster Settings)

- `enable`: Whether to enable the real-time broadcaster.
- `delay`: The delay time for packet transmission (used for adjusting TTS broadcaster lag).
  Packets are written to the file and `games.json` after this delay, keeping their order. `0` writes immediately. When the server stops, pending packets are written at once.
- `output_dir`: The directory for real-time broadcast logs.
  Please be aware that all files in this directory will be made public.
- `filename`: The filename for the real-time broadcast logs.
  No extension is needed. `{game_id}` will be replaced with the game ID, `{timestamp}` with the timestamp, and `{teams}` with the team names.

`games.json` lists only games being broadcast; finished games (once their delayed packets are written) are removed. The server fails to start if the output directory cannot be initialized.

> [!NOTE]
> The real-time broadcaster is a feature for broadcasting the progress of the game in real-time.\
> It can be checked at [aiwolfdial.github.io/aiwolf-nlp-viewer/realtime](https://aiwolfdial.github.io/aiwolf-nlp-viewer/realtime).
> When `server.web.enable` is `true`, the files are still written but not served from `/realtime`.

## tts_broadcaster (TTS Broadcaster Settings)

> [!NOTE]
> The TTS broadcaster is a feature for playing in-game speech as audio.\
> Voice synthesis is done using [VOICEVOX/voicevox_engine](https://github.com/VOICEVOX/voicevox_engine).

We recommend using the Docker image provided by VOICEVOX.\
`docker run --rm -p '127.0.0.1:50021:50021' voicevox/voicevox_engine:cpu-latest`

During the game server's operation, the VOICEVOX server must always be running.

Only daytime talk (`talk`) and the game start/end announcements are voiced. `/tts` can be listened to while a game is in progress, so whispers are not voiced.

Utterances are put into a per-game queue (up to 256 entries) and synthesized one at a time in order. The game does not wait for synthesis or playback, so the stream may lag behind the game. Utterances arriving while the queue is full are not voiced and a warning is logged. Utterances remaining at the end of a game are synthesized before the worker exits. Stopping the server also waits for synthesis, but gives up after 30 seconds.

After the last utterance is synthesized, the playlist is terminated with `#EXT-X-ENDLIST`. Segments are deleted after the total playback time plus one minute. Anything not deleted before the server stops is removed on the next startup. The server fails to start if that startup cleanup fails.

- `enable`: Whether to enable the TTS broadcaster.
- `async`: Kept for compatibility; the value is not used. Speech synthesis always runs asynchronously from the game.
- `target_duration`: The length of one segment.
- `segment_dir`: The directory for outputting segments.
  Please be aware that all files in this directory will be made public.
- `temp_dir`: The directory for temporary files.
  If left blank, the OS-dependent temporary directory will be used.
- `host`: The hostname of the VOICEVOX server.
- `timeout`: Timeout per utterance, applied separately to VOICEVOX generation and to the ffmpeg/ffprobe conversion.
- `ffmpeg_path`: The path to ffmpeg.
- `ffprobe_path`: The path to ffprobe.
- `convert_args`: Arguments for generating a segment if the generated audio doesn't meet the segment length.
- `duration_args`: Arguments to retrieve the length of the generated audio.
- `pre_convert_args`: Arguments for pre-conversion if the generated audio exceeds the segment length.
- `split_args`: Arguments for splitting pre-converted audio into segments.
