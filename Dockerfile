# Обновление: .github/workflows/runtime.yaml, проверка подписи — в README.
ARG RUNTIME=ghcr.io/drsdgdbye/yt_dw-runtime@sha256:9fdd9267e66d733ccdcbbf1e089a3d330e087dc955105758392599872c7fe330
FROM golang:1.26 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go health.go ./
COPY config/ config/
COPY internal/ internal/
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /out/app .

FROM ${RUNTIME}
WORKDIR /app
COPY --link application.yaml ./application.yaml
COPY --link script/yt_dw.sh ./script/yt_dw.sh
COPY --link --from=builder /out/app ./app
HEALTHCHECK --interval=10s --timeout=3s --start-period=20s --retries=3 CMD ["/app/app", "healthcheck"]
ENTRYPOINT ["/app/app"]
