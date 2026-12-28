# ============================================================
# Stage 1: Build
# ============================================================
FROM golang:1.26 AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY main.go health.go ./
COPY config/ config/
COPY internal/ internal/

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build \
        -ldflags="-s -w" \
        -o /out/app .

# ============================================================
# Stage 2: Downloads (binaries only, not shipped)
# ============================================================
FROM debian:12-slim AS downloads

RUN apt-get update && \
    apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        unzip && \
    rm -rf /var/lib/apt/lists/* && \
    mkdir -p /dl/.deno/bin

# yt-dlp (standalone binary, no python needed)
RUN curl -fsSL --retry 3 \
    https://github.com/yt-dlp/yt-dlp/releases/download/2026.12.12/yt-dlp_linux \
    -o /dl/yt-dlp && \
    echo '57fb976d662123be366065e364f0f4a8924007c2988c7b1ca3b309201333cc7a  /dl/yt-dlp' | sha256sum -c - && \
    chmod +x /dl/yt-dlp

# Deno — ставим в /root/.deno/bin/deno (путь, который ждёт yt_dw.sh)
RUN curl -fsSL --retry 3 https://github.com/denoland/deno/releases/download/v2.9.10/deno-x86_64-unknown-linux-gnu.zip -o /tmp/deno.zip && \
    echo '8ce63c0f2940d01c56d01c24669876398f2308ace98791f0648e882e09cb2b63  /tmp/deno.zip' | sha256sum -c - && \
    unzip /tmp/deno.zip deno -d /dl/.deno/bin

# ============================================================
# Stage 3: Runtime
# ============================================================
FROM debian:12-slim

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && \
    apt-get install -y --no-install-recommends \
        ca-certificates \
        curl ffmpeg && \
    rm -rf /var/lib/apt/lists/*

# -------------------------
# Storage
# -------------------------
RUN install -d -m 0700 /var/lib/yt_dw /var/tmp/yt_dw/media

VOLUME ["/var/lib/yt_dw"]

# -------------------------
# Application
# -------------------------
RUN mkdir -p /app
WORKDIR /app

COPY --from=downloads /dl/yt-dlp /usr/local/bin/yt-dlp
COPY --from=downloads /dl/.deno/bin/deno /root/.deno/bin/deno
RUN ffmpeg -hide_banner -encoders | grep -qw libx264 && ffmpeg -hide_banner -encoders | grep -qw aac && ffprobe -version

COPY --from=builder /out/app ./app
COPY application.yaml ./application.yaml
COPY script/yt_dw.sh ./script/yt_dw.sh

HEALTHCHECK --interval=10s --timeout=3s --start-period=20s --retries=3 CMD ["/app/app", "healthcheck"]
ENTRYPOINT ["/app/app"]
