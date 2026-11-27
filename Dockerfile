FROM golang:1.26.10-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /out/signplex ./cmd/signplex

FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 signplex \
    && adduser -S -u 10001 -G signplex signplex \
    && mkdir -p /data \
    && chown signplex:signplex /data
COPY --from=build /out/signplex /usr/local/bin/signplex
ENV SIGNPLEX_DATA_DIR=/data
VOLUME ["/data"]
USER signplex
ENTRYPOINT ["/usr/local/bin/signplex"]
CMD ["help"]
