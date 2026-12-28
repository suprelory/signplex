FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
COPY web/patches/ ./patches/
RUN npm install -g "$(node -p 'require("./package.json").packageManager')" && pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm run build

FROM --platform=$BUILDPLATFORM golang:1.26.10-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web/embed.go ./web/embed.go
COPY --from=web /src/web/dist ./web/dist
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION#v}" -o /out/signplex ./cmd/signplex

FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 signplex \
    && adduser -S -u 10001 -G signplex signplex \
    && mkdir -p /data \
    && chown signplex:signplex /data
COPY --from=build /out/signplex /usr/local/bin/signplex
ENV SIGNPLEX_DATA_DIR=/data SIGNPLEX_LISTEN=0.0.0.0:8080
EXPOSE 8080
VOLUME ["/data"]
USER signplex
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/usr/local/bin/signplex", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/signplex"]
