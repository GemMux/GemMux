# Stage 1: Build embedded React/Vite WebUI
FROM oven/bun:1-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/bun.lock* ./
RUN bun install
COPY web/ ./
RUN bun run build

# Stage 2: Build zero-CGO Go binary
FROM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
COPY sdk/go.mod ./sdk/
RUN go mod download
COPY . .
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/gemmux ./cmd/gemmux

# Stage 3: Minimal scratch/distroless runtime
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /data
COPY --from=go-builder /out/gemmux /usr/local/bin/gemmux
EXPOSE 8080
VOLUME ["/data"]
ENV GEMMUX_CONFIG=/data/config.yaml
ENTRYPOINT ["gemmux"]
