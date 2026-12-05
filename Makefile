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
	GOMEMLIMIT=1024MiB nice -n 10 go build -p 4 -o bin/$(OS)/cel github.com/arkadijs/hubctl/cmd/cel
.PHONY: cel

build:
	GOMEMLIMIT=1024MiB nice -n 10 go build -p 4 \
		-o bin/$(OS)/hubctl \
		-ldflags="-s -w \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/util.ref=$(REF)' \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/util.commit=$(COMMIT)' \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/util.buildAt=$(BUILD_AT)' \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/metrics.DDKey=$(DD_CLIENT_API_KEY)'" \
		github.com/arkadijs/hubctl/cmd/hubctl
.PHONY: build

build-with-api:
	GOMEMLIMIT=1024MiB nice -n 10 go build -p 4 \
		-o bin/$(OS)/hubctl \
		-tags="api" \
		-ldflags="-s -w \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/util.ref=$(REF)' \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/util.commit=$(COMMIT)' \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/util.buildAt=$(BUILD_AT)' \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/metrics.MetricsServiceKey=$(METRICS_API_SECRET)' \
		-X 'github.com/arkadijs/hubctl/cmd/hubctl/metrics.DDKey=$(DD_CLIENT_API_KEY)'" \
		github.com/arkadijs/hubctl/cmd/hubctl
.PHONY: build-with-api

fmt:
	go fmt github.com/arkadijs/hubctl/...
.PHONY: fmt

vet:
	GOMEMLIMIT=1024MiB nice -n 10 go vet -p 4 -composites=false github.com/arkadijs/hubctl/...
.PHONY: vet

lint:
	GOMEMLIMIT=1024MiB nice -n 10 golangci-lint run --concurrency=4 ./...
.PHONY: lint

loc: bin/$(OS)/gocloc
	@$(GOBIN)/gocloc cmd/hubctl --not-match-d='cmd/hubctl/bindata'
.PHONY: loc

staticcheck: bin/$(OS)/staticcheck
	@$(GOBIN)/staticcheck github.com/arkadijs/hubctl/...
.PHONY: staticcheck

test:
	GOMEMLIMIT=1024MiB nice -n 10 go test -p 4 -timeout 60s github.com/arkadijs/hubctl/cmd/hubctl/...
.PHONY: test

clean:
	@rm -f hub hubctl cel bin/hub bin/hubctl bin/cel
	@rm -rf bin/darwin* bin/linux* bin/windows*
.PHONY: clean
