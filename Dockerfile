FROM golang:1.24-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags="-s -w" \
    -o /mdata-bridge \
    ./cmd/mdata-bridge/

# Extension image
FROM scratch

COPY --from=builder /mdata-bridge /usr/local/bin/mdata-bridge
COPY extension/manifest.yaml /
COPY extension/mdata-bridge.yaml /usr/local/etc/containers/

ENTRYPOINT ["/usr/local/bin/mdata-bridge"]
