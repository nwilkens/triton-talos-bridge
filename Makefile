BINARY := mdata-bridge
IMAGE_REPO ?= ghcr.io/nwilkens/mdata-bridge
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")

.PHONY: build test clean extension lint

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
		-ldflags="-s -w -X main.version=$(VERSION)" \
		-o bin/$(BINARY) ./cmd/mdata-bridge/

test:
	go test -v ./pkg/mdata/...

lint:
	golangci-lint run ./...

extension:
	docker build -t $(IMAGE_REPO):$(VERSION) .

push: extension
	docker push $(IMAGE_REPO):$(VERSION)

clean:
	rm -rf bin/
