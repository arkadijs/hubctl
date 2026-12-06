# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

.DEFAULT_GOAL := build

OS := $(shell go env GOOS)

export GOBIN := $(abspath .)/bin/$(OS)
export PATH  := $(GOBIN):$(PATH)

REF      ?= $(shell git rev-parse --abbrev-ref HEAD)
COMMIT   ?= $(shell git rev-parse HEAD | cut -c-7)
BUILD_AT ?= $(shell date +"%Y.%m.%d %H:%M %Z")

install: bin/$(OS)/gocloc bin/$(OS)/staticcheck bin/$(OS)/gotests
bin/$(OS)/gocloc:
	go install github.com/hhatto/gocloc/cmd/gocloc@latest
bin/$(OS)/staticcheck:
	go install honnef.co/go/tools/cmd/staticcheck@latest
bin/$(OS)/gotests:
	go install github.com/cweill/gotests/gotests@latest

cel:
	go build -o bin/$(OS)/cel github.com/arkadijs/hubctl/cmd/cel
.PHONY: cel

build:
	go build -trimpath \
		-o bin/$(OS)/hubctl \
		-ldflags="-s -w \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/util.ref=$(REF)' \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/util.commit=$(COMMIT)' \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/util.buildAt=$(BUILD_AT)'" \
		github.com/arkadijs/hubctl/cmd/hubctl
.PHONY: build

# Small, fully static, musl-toolchain build (runs on Alpine and any glibc distro).
# Built inside golang:alpine so the toolchain, net/os-user resolvers and linker are musl-based;
# the result has no dynamic loader dependency (ldd: "not a dynamic executable").
# Override GOARCH to cross-compile, e.g. `make build-musl GOARCH=arm64`.
# `make build-musl UPX=1` additionally compresses the binary (~5x smaller: 63 MB -> 13 MB, but ~1s slower start-up because of LZMA).
# (inside the container the switch is called USE_UPX: upx(1) itself parses $UPX as command-line options)
GOARCH     ?= $(shell go env GOARCH)
GO_IMAGE   ?= golang:1.26-alpine
MUSL_BUILD_AT ?= $(shell date -u +%Y.%m.%d_%H:%MZ)
MUSL_OUT   := bin/linux-musl/hubctl-linux-$(GOARCH)-musl
build-musl:
	@mkdir -p bin/linux-musl
	docker run --rm -v "$(CURDIR)":/src -w /src \
		-e CGO_ENABLED=0 -e GOOS=linux -e GOARCH=$(GOARCH) -e GOFLAGS=-buildvcs=false \
		-e REF="$(REF)" -e COMMIT="$(COMMIT)" -e BUILD_AT="$(MUSL_BUILD_AT)" \
		-e OUT="$(MUSL_OUT)" -e USE_UPX="$(UPX)" \
		-e HOST_UID="$(shell id -u)" -e HOST_GID="$(shell id -g)" \
		$(GO_IMAGE) sh -euc '\
			go build -trimpath -tags "netgo osusergo" -o "$$OUT" \
				-ldflags "-s -w \
				-X github.com/arkadijs/hubctl/cmd/hubctl/util.ref=$$REF \
				-X github.com/arkadijs/hubctl/cmd/hubctl/util.commit=$$COMMIT \
				-X github.com/arkadijs/hubctl/cmd/hubctl/util.buildAt=$$BUILD_AT" \
				./cmd/hubctl; \
			if [ -n "$$USE_UPX" ]; then apk add --no-cache upx >/dev/null && upx --best --lzma -q "$$OUT"; fi; \
			chown "$$HOST_UID:$$HOST_GID" "$$OUT"'
	@ls -l "$(MUSL_OUT)"
.PHONY: build-musl

# Local single-arch runner image from the musl binary: `make image` (needs Docker).
# Multi-arch images are built and published by CI (.github/workflows/image.yaml).
IMAGE          ?= ghcr.io/arkadijs/hubctl
IMAGE_TAG      ?= dev
EXTENSIONS_REF ?= main
image: build-musl
	docker build \
		--build-arg TARGETARCH=$(GOARCH) \
		--build-arg EXTENSIONS_REF=$(EXTENSIONS_REF) \
		--build-arg VERSION=$(REF) \
		--build-arg REVISION=$(COMMIT) \
		-t $(IMAGE):$(IMAGE_TAG) .
.PHONY: image

fmt:
	go fmt github.com/arkadijs/hubctl/...
.PHONY: fmt

vet:
	go vet -composites=false github.com/arkadijs/hubctl/...
.PHONY: vet

lint:
	golangci-lint run ./...
.PHONY: lint

loc: bin/$(OS)/gocloc
	@$(GOBIN)/gocloc cmd/hubctl --not-match-d='cmd/hubctl/bindata'
.PHONY: loc

staticcheck: bin/$(OS)/staticcheck
	@$(GOBIN)/staticcheck github.com/arkadijs/hubctl/...
.PHONY: staticcheck

test:
	go test -timeout 10m github.com/arkadijs/hubctl/cmd/hubctl/...
.PHONY: test

clean:
	@rm -f hub hubctl cel bin/hub bin/hubctl bin/cel
	@rm -rf bin/darwin* bin/linux* bin/windows*
.PHONY: clean
