# Stage 1: Build embedded React/Vite WebUI
FROM --platform=$BUILDPLATFORM oven/bun:1-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/bun.lock* ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run build

# Stage 2: Build zero-CGO Go binary
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=0.4.1
ARG COMMIT=none
ARG BUILD_DATE=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${BUILD_DATE}" \
    -o /out/gemmux ./cmd/gemmux

# Stage 3: Minimal non-root Alpine runtime
FROM alpine:3.25
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -H -u 10001 gemmux
WORKDIR /app
RUN mkdir -p /app/data /app/plugins \
    && chown -R gemmux:gemmux /app
COPY --from=go-builder /out/gemmux /usr/local/bin/gemmux
USER gemmux
EXPOSE 8080
VOLUME ["/app/data", "/app/plugins"]
ENV GEMMUX_CONFIG=/app/config.yaml
ENTRYPOINT ["gemmux"]
