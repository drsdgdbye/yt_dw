# Начальный runtime — проверенный релиз v1.4.0. Обновление: .github/workflows/runtime.yaml.
ARG RUNTIME=ghcr.io/drsdgdbye/yt_dw@sha256:a26392ce6045eef7f5c1aa1bb04cecd9633499af5aa7f49fe1fe1822e879221d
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
