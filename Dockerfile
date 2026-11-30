# Build stage
FROM golang:1.26-alpine AS builder

WORKDIR /app

# Install build dependencies
RUN apk add --no-cache git

# Copy go mod files
COPY go.mod go.sum ./
RUN go mod download

# Copy server source code
COPY pkg ./pkg
COPY internal/server ./internal/server
COPY cmd/server ./cmd/server

# Build binary
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-w -s" -o clipgear-server ./cmd/server

# Runtime stage
FROM alpine:3.21

WORKDIR /app

# Install ca-certificates, tzdata and healthcheck utilities
RUN apk add --no-cache ca-certificates tzdata wget curl

# Create non-root user
RUN adduser -D -u 1000 clipgear \
    && mkdir -p /app/logs \
    && chown -R clipgear:clipgear /app

# Copy binary from builder
COPY --from=builder /app/clipgear-server /usr/local/bin/clipgear-server
RUN ln -s /usr/local/bin/clipgear-server /app/clipgear-server

# Switch to non-root user
USER clipgear

# Default environment variables
ENV TZ=Asia/Shanghai \
    LISTEN_ADDR=":8090" \
    REGISTRATION_MODE="invite_code" \
    DEFAULT_USER_QUOTA_MB="1024" \
    MAX_SINGLE_BLOB_MB="64" \
    TOMBSTONE_RETENTION_DAYS="60" \
    S3_REGION="us-east-1" \
    S3_BUCKET="clipgear" \
    S3_USE_SSL="true" \
    S3_PATH_STYLE="true"

EXPOSE 8090

ENTRYPOINT ["clipgear-server"]
CMD ["serve"]
