# About the Architecture

[architecture in Japanese](/doc/ja/architecture.md)

The Web endpoints /agent/v1 and /mcp share [agentsession](agent-api.md). Each seat uses an internal /ws connection and stores its own incoming data independently of spectator views.

This document describes the internal structure of the server and its extension points.
For the rules of the game itself, please refer to [Game Logic Implementation](/doc/en/logic.md).

## Overview

The server runs with one configuration file per process.
Agents connect over WebSocket, and a game is created once the required number of agents has gathered.
Multiple games proceed concurrently within a single process.

```mermaid
flowchart LR
    A["Agent"] -->|"WebSocket /ws"| T["transport"]
    T --> W["matchmaking<br/>waiting room"]
    W --> M["orchestrator<br/>GameManager"]
    T --> R["room<br/>Manager"]
    R --> G2["logic<br/>Game"]
    B["Browser"] -->|"HTTP /api/v1/rooms, SSE"| T
    M --> G["logic<br/>Game"]
    G --> O["observer<br/>GameObserver"]
    G2 --> O
    O --> S1["service<br/>JSON logger"]
    O --> S2["service<br/>game logger"]
    O --> S3["service<br/>realtime broadcaster"]
    O --> S4["service<br/>TTS broadcaster"]
    O --> S5["observer/livestate<br/>REST API and SSE"]
```

## Package Layout

| Package | Responsibility |
| --- | --- |
| `transport` | Accepting WebSocket connections, HTTP router, REST API, token verification, signal handling |
| `orchestrator` | `GameManager`. Handles creation and disposal of games once matching succeeds |
| `matchmaking` | Waiting room, match optimizer, analysis and reduction of match history |
| `room` | Room management for the Web UI. Seats, sessions, and per-viewer event projection |
| `logic` | Game logic. Day progression, each phase, aggregation and limiting of speeches |
| `model` | Data structures such as configuration, packets, and agents |
| `observer` | The interface for game event notification and the shared broadcasting implementation |
| `service` | Implementations of observer. JSON logging, game logging, realtime broadcasting, TTS broadcasting |
| `store` | Persistence of the match optimizer state |
| `util` | Helper functions for authentication, length counting, profile generation, and so on |
| `web` | Embedding of the Web UI static files (`embed.FS`) |

The direction of dependency is `transport` → `orchestrator` / `room` → `logic` → `observer` → `model`.
`model` depends on no other package, and `observer` depends only on `model`.

## Port Separation

When `server.web.enable` is `true`, a single process starts two listeners.

- `server.web_socket` (default 6667): The agent-facing `/ws` and `/api/v1` (health checks, etc.). Connections carrying the `room_id` + `seat_token` query are assigned to a seat in `room.Manager` instead of the waiting room.
- `server.web` (default 6666): The Web UI and the `/api/v1/rooms` room APIs for humans. `/ws` and `/api/v1/games` are not published here.

Room games are created by `room.Manager` through a separate path from `matchmaking.GameManager`.\
After the `NAME` response, the same connection reader handles Ping/Pong while waiting and passes its message channel to `Agent` when a game starts. A seat disconnected before the start returns to the unconnected state.\
Game events are recorded into the room history via a dedicated recorder (`room/gameRecorder`, an observer implementation), filtered by each viewer's perspective (public / own agent / omniscient), and delivered over SSE.

`room.Manager` serializes quick joins from public room selection through seat reservation. The seat stores the event sequence at death and the owner’s perspective. SSE and history use the same visibility rules.

## From Startup to a Game

1. `main.go` loads `.env`. Development builds (such as `go run`, where version information is not embedded) read `./config/.env`, while release builds read `./.env`.
2. It loads the configuration file specified by `-c` and applies the environment variable overrides.
3. `transport.NewServer` builds each sink (loggers and broadcasters) and the `GameManager` according to the configuration.
4. When an agent connects to `/ws`, the server obtains its name via a `NAME` request and registers it in the waiting room, using the name without its trailing digits as the team name.
5. Once the required number of agents has gathered, `GameManager` creates a `logic.Game` and runs it in a dedicated goroutine.
6. When the game finishes, it is removed from the registry and the connections are closed.

Upon receiving `SIGTERM` / `SIGINT` / `SIGHUP`, the server stops accepting new connections and room creation, joining, and starting.
It waits for all waiting-room and room games in progress to finish (for rooms, including saving the replay), then stops the rental AI and the HTTP servers.
During this period, `GET /api/v1/readyz` returns `503`.

## Matching

- When `matching.self_match` is `true`, only agents with the same team name are matched. This is the default for development.
- When it is `false`, agents with different team names are matched.
- When `matching.is_optimize` is additionally `true`, a match schedule is created in advance so that the combinations of teams and roles are balanced. The progress is saved to `matching.output_path`, so the schedule resumes even after the process is restarted.

Use `-a` (analysis mode) to aggregate the match schedule, and `-r` / `-s` / `-d` (reduction mode) to reduce it.

## Game Progression

`logic.Game` executes the configured day and night section phases in order.
The phase composition is defined by `logic.day_phases` / `logic.night_phases` in the configuration file, and corresponds to the `talk` / `whisper` / `execution` / `divine` / `guard` / `attack` actions.

The communication mode for talk and whisper branches on whether `duration` is set.

- Without `duration`: turn-based mode (`logic/communication_turn.go`)
- With `duration`: group chat mode (`logic/communication_freeform.go`)

In both modes, the validation of speech count, length, and skip count is shared in `logic/communication_session.go`.

## Output via Observers

`logic` does not touch files or HTTP directly; it notifies semantic events to `observer.GameObserver`.
Formatting such as CSV layout and broadcast packet assembly is entirely the responsibility of the sinks.

`transport.Server.newObserver` gathers the enabled sinks according to the configuration, combines them into one with `observer.NewComposite`, and passes it to the game.

| Sink | Output | Configuration |
| --- | --- | --- |
| `service.JSONLogger` | JSON log of the communication between the server and agents | `json_logger` |
| `service.GameLogger` | Game log compatible with the previous game server | `game_logger` |
| `service.RealtimeBroadcaster` | JSONL file for realtime broadcasting | `realtime_broadcaster` |
| `service.TTSBroadcaster` | Audio segments generated by VOICEVOX | `tts_broadcaster` |
| `observer/livestate.LiveState` | Current state for the REST API and SSE | Always enabled |

To add an output, implement `observer.GameObserver` and register it in `newObserver`.
`OnFreeformTalk` is an additional notification sent alongside `OnTalk` in freeform mode. Record talk in `OnTalk`.
Embedding `observer.NoopObserver` lets you implement only the events you need.

## Types for Immutability

Values passed to observers and the REST API are converted into read-only view types that cannot reach internal state.

- `model.AgentView` / `model.TalkView`: representations of agents and speeches that do not contain `Connection` or channels
- `model.GameSnapshot`: the value-type snapshot returned by `GameManager` and the API
- `model.RulesetView` / `model.SettingView`: getter-only interfaces. Each game holds its own copy, so the configuration never changes after a game starts

## Environment Variables

The following can be specified in `.env` or in the process environment.

| Environment Variable | Purpose |
| --- | --- |
| `SECRET_KEY` | The secret key for token verification when `server.authentication.enable` is `true` (at least 32 bytes) |
| `HOST` | Overrides `server.web_socket.host` |
| `PORT` | Overrides `server.web_socket.port` |
| `PUBLIC_WS_URL` | Overrides `server.web_socket.public_url` |
| `WEB_HOST` | Overrides `server.web.host` |
| `WEB_PORT` | Overrides `server.web.port` |
| `OPENAI_API_KEY` | API key used by the rental AI (rental is disabled when unset) |
| `AIWOLF_RENTAL_DAILY_USD` | Daily budget cap in USD for the rental AI (disabled when unset or 0) |
| `AIWOLF_RENTAL_MATCH_USD` | Per-match budget cap in USD (default: the smaller of the daily cap and 1.0) |
| `AIWOLF_DATA_DIR` | Where usage data is stored (default `data`) |
| `AIWOLF_REPLAY_DIR` | Where match replays are stored (default `data/room-replays`) |

`HOST` and `PORT` exist so that the listening address can be changed for container execution without editing the configuration file.
When they are not set, the values from the configuration file are used.

## Docker

The `Dockerfile` places a statically linked binary built with CGO disabled into a distroless image.
Because `config/*.yml` is bundled, the image can also run on its own.\
The image sets `HOST` / `WEB_HOST` to `0.0.0.0`, `AIWOLF_DATA_DIR` to `/data`, and `AIWOLF_REPLAY_DIR` to `/data/room-replays`. Mount a volume at `/data` to keep records.

```bash
docker build -t aiwolf-nlp-server .
docker run --rm -p 6666:6666 -p 6667:6667 -v aiwolf-data:/data aiwolf-nlp-server
```

```bash
docker compose up --build
```

`docker-compose.yml` mounts `./config` and `./log`, and specifies `HOST` / `PORT` through environment variables.
`stop_grace_period` is set to 10 minutes so that games can finish on shutdown. Games running longer are killed.
The container runs in `/` as uid 65532, so the `./log/...` paths in the configuration are written to `./log` on the host.
On a Linux host, run `mkdir -p log && sudo chown -R 65532:65532 log` before starting. A `./log` created by Docker is owned by root and is not writable.
To use TTS, uncomment the `voicevox` service and set `tts_broadcaster.host` in the configuration file to `http://voicevox:50021`.
Since the image does not include ffmpeg, you need to build a separate image that contains it when using TTS.

## Testing

The files under `test/` are integration tests that actually start the server, connect `TestClient` instances, and play through a full game.
They use the configurations in `test/config/*.yml`, and the port is assigned by searching for a free one in the range 49152–65535.

```bash
go test -race ./...
```
