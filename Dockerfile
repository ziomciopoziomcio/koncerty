# syntax=docker/dockerfile:1
FROM golang:1.23-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/koncerty ./cmd/server

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata wget && \
    mkdir -p /app/data

WORKDIR /app
COPY --from=builder /out/koncerty /app/koncerty

ENV PORT=8080 \
    DB_PATH=/app/data/koncerty.db \
    TZ=Europe/Warsaw

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/health || exit 1

ENTRYPOINT ["/app/koncerty"]
