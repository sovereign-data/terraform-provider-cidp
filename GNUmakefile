BINARY_NAME=terraform-provider-cidp
# Local-install version. Must satisfy the examples' `version = "~> 0.1"`.
PROVIDER_VERSION?=0.1.0
INSTALL_DIR=$(HOME)/.terraform.d/plugins/registry.terraform.io/sovereign-data/cidp/$(PROVIDER_VERSION)/$$(go env GOOS)_$$(go env GOARCH)

default: build

.PHONY: build
build:
	go build -ldflags "-X main.version=$(PROVIDER_VERSION)" -o $(BINARY_NAME) .

.PHONY: install
# Installs into the local filesystem mirror so `terraform init` finds it.
install: build
	mkdir -p $(INSTALL_DIR)
	go build -ldflags "-X main.version=$(PROVIDER_VERSION)" -o $(INSTALL_DIR)/$(BINARY_NAME)_v$(PROVIDER_VERSION) .

.PHONY: test
# Unit tests: the client against the fake, and real terraform plans/applies
# (plugin-testing UnitTest) against the fake. Needs terraform on PATH.
test:
	go test ./... -count=1

.PHONY: race
race:
	go test ./... -count=1 -race

.PHONY: lint
lint:
	golangci-lint run ./...

.PHONY: vet
vet:
	go vet ./...

.PHONY: fmt
fmt:
	gofmt -w .
	terraform fmt -recursive examples/

.PHONY: fmtcheck
fmtcheck:
	@test -z "$$(gofmt -l .)" || (gofmt -l .; exit 1)
	terraform fmt -check -recursive examples/

.PHONY: check
# Full local quality gate.
check: fmtcheck vet lint test

.PHONY: docs
docs:
	go generate ./...

.PHONY: clean
clean:
	rm -f $(BINARY_NAME)

.PHONY: help
help:
	@echo "terraform-provider-cidp — make targets:"
	@grep -hoE '^[a-zA-Z][a-zA-Z_-]+:' $(MAKEFILE_LIST) | tr -d ':' | sort -u | sed 's/^/  /'
