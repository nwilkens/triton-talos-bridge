FROM golang:1.25-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags="-s -w" \
    -o /mdata-bridge \
    ./cmd/mdata-bridge/

# Extension image — Talos expects /manifest.yaml + /rootfs/ overlay
FROM scratch

COPY extension/manifest.yaml /manifest.yaml
COPY extension/mdata-bridge.yaml /rootfs/usr/local/etc/containers/mdata-bridge.yaml
COPY --from=builder /mdata-bridge /rootfs/usr/local/lib/containers/mdata-bridge/usr/local/bin/mdata-bridge
