FROM golang:1.26-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY pkg ./pkg
COPY internal/server ./internal/server
COPY cmd/server ./cmd/server

RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/clipgear-server ./cmd/server

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -H -u 10001 clipgear

COPY --from=builder /out/clipgear-server /usr/local/bin/clipgear-server

USER clipgear

EXPOSE 8090

ENTRYPOINT ["/usr/local/bin/clipgear-server"]
CMD ["serve"]
