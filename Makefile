BINARY := mdata-bridge
IMAGE_REPO ?= ghcr.io/nwilkens/mdata-bridge
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
TALOS_VERSION ?= v1.12.5
LOCAL_REGISTRY_PORT ?= 5180

.PHONY: build test clean extension image lint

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

# Build a Talos nocloud image with the mdata-bridge extension baked in.
# Spins up an ephemeral local registry so the imager container (running
# with --net=host) can pull the locally-built extension image.
image: extension
	@mkdir -p _out
	@docker rm -f talos-ext-registry 2>/dev/null || true
	docker run -d --name talos-ext-registry -p $(LOCAL_REGISTRY_PORT):5000 \
		registry:2
	docker tag $(IMAGE_REPO):$(VERSION) \
		localhost:$(LOCAL_REGISTRY_PORT)/mdata-bridge:$(VERSION)
	docker push localhost:$(LOCAL_REGISTRY_PORT)/mdata-bridge:$(VERSION)
	docker run --rm --privileged \
		--net=host \
		-v /dev:/dev \
		-v $(CURDIR)/_out:/out \
		ghcr.io/siderolabs/imager:$(TALOS_VERSION) \
		nocloud \
		--system-extension-image localhost:$(LOCAL_REGISTRY_PORT)/mdata-bridge:$(VERSION); \
	ret=$$?; \
	docker rm -f talos-ext-registry; \
	exit $$ret

push: extension
	docker push $(IMAGE_REPO):$(VERSION)

clean:
	rm -rf bin/ _out/
