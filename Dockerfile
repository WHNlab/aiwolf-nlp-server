# syntax=docker/dockerfile:1

# ---- build stage ----
FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

# バージョン情報はリリースワークフローと同じ方法で埋め込む。
ARG VERSION=docker
ARG REVISION=unknown
ARG BUILD=docker
RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags "-X main.version=${VERSION} -X main.revision=${REVISION} -X main.build=${BUILD}" \
    -o /out/aiwolf-nlp-server .
# COPY --chmod が転送先のディレクトリにも効く環境があるため、読み取りと探索の権限を別々に設定する。
RUN mkdir -p /out/data/room-replays /out/log /out/cache /out/config \
    && cp /src/config/*.yml /out/config/ \
    && chmod 0755 /out/config \
    && chmod 0444 /out/config/*.yml

# ---- runtime stage ----
# CGO無効の静的バイナリ向けに最小の distroless/static を使う。
# イメージを軽量に保つためTTS（ffmpeg/VOICEVOX）は含めない。VOICEVOXは別コンテナで動かし
# 設定ファイルの tts_broadcaster.host で接続する。
FROM gcr.io/distroless/static:nonroot
# 設定の相対パス（./log、./cache）をマウント先の /log、/cache に向ける。
WORKDIR /
COPY --from=build /out/aiwolf-nlp-server /aiwolf-nlp-server
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build --chown=65532:65532 /out/log /log
COPY --from=build --chown=65532:65532 /out/cache /cache
COPY --from=build /out/config /config

# 既定の待ち受けはループバックのため、コンテナ外から接続できるようにし、記録は用意済みの /data へ保存する。
ENV HOST=0.0.0.0 \
    WEB_HOST=0.0.0.0 \
    AIWOLF_DATA_DIR=/data \
    AIWOLF_REPLAY_DIR=/data/room-replays

ARG WEB_EXPOSE=6666
ARG WS_EXPOSE=6667
EXPOSE ${WEB_EXPOSE} ${WS_EXPOSE}
ENTRYPOINT ["/aiwolf-nlp-server"]
CMD ["-c", "/config/default_5.yml"]
