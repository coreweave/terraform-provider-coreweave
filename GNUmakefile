default: fmt lint install generate

build:
	go build -v ./...

# Variables
PROVIDER_NAME := coreweave
VERSION := 1.0.0
OS := $(shell go env GOOS)
ARCH := $(shell go env GOARCH)
PLUGIN_DIR := $(HOME)/.terraform.d/plugins/terraform.local/coreweave/$(PROVIDER_NAME)/$(VERSION)/$(OS)_$(ARCH)
BINARY_NAME := terraform-provider-$(PROVIDER_NAME)_v$(VERSION)

TEST_ACC_SWEEP_ZONE?=US-LAB-01A
TEST_ACC_SWEEP_RUN?=
TEST_ACC_SWEEP_ALLOW_FAILURES?=false
TEST_ACC_SWEEP_PARALLEL?=4
TEST_ACC_SWEEP_TIMEOUT?=45m
SWEEP_DRY_RUN?=false
TEST_ACC_PARALLEL?=
TEST_ACC_TIMEOUT?=45m
NONBLOCKING_RESULTS_DIR?=$(CURDIR)/.test-results/nonblocking-acceptance

export CGO_ENABLED?=0

# this can be overridden to skip pre-install cleanup
PREINSTALL := clean

# Gather all Go source files, which is useful for deciding when to rebuild
gofiles = go.mod go.sum $(shell find . -type f -name '*.go')

# Build and install the provider binary
install: $(PREINSTALL) $(PLUGIN_DIR)/$(BINARY_NAME)
.NOTPARALLEL: install

$(PLUGIN_DIR)/$(BINARY_NAME): $(gofiles)
	mkdir -p $(PLUGIN_DIR)
	go build -o $(PLUGIN_DIR)/$(BINARY_NAME)
	chmod +x $(PLUGIN_DIR)/$(BINARY_NAME)
	@echo "Provider binary installed at $(PLUGIN_DIR)/$(BINARY_NAME)"

debug:
	go build -gcflags=all='-N -l' -o __debug_bin_manual . && dlv exec --accept-multiclient --continue --headless ./__debug_bin_manual -- -debug

# Clean up the generated binary
clean:
	rm -f $(PLUGIN_DIR)/$(BINARY_NAME) ./__debug_*
	@echo "Cleaned up $(PLUGIN_DIR)/$(BINARY_NAME)"

lint:
	golangci-lint run

generate:
	cd tools; go generate ./...

fmt:
	gofmt -s -w -e .

test:
	go test -v -cover -timeout=120s -parallel=10 ./...

SUITES?=caller_identity cks networking object_storage inference container_registry iam observability

testacc-sweep:
	@set -e; for suite in $(SUITES); do \
		SWEEP_DRY_RUN='$(SWEEP_DRY_RUN)' TEST_ACC_SWEEP_PARALLEL='$(TEST_ACC_SWEEP_PARALLEL)' go test -v -timeout='$(TEST_ACC_SWEEP_TIMEOUT)' ./coreweave/$$suite -sweep='$(TEST_ACC_SWEEP_ZONE)' $(if $(TEST_ACC_SWEEP_RUN),-sweep-run='$(TEST_ACC_SWEEP_RUN)') -sweep-allow-failures='$(TEST_ACC_SWEEP_ALLOW_FAILURES)'; \
	done

testacc:
	@set -e; for suite in $(SUITES); do \
		TF_ACC=1 go test -v -cover -timeout=$(TEST_ACC_TIMEOUT) $(if $(TEST_ACC_PARALLEL),-parallel=$(TEST_ACC_PARALLEL)) ./coreweave/$$suite; \
	done

testacc-nonblocking: SHELL := /bin/bash
# Drain after renderer failure so broken pipes cannot interrupt tests or truncate the archive.
testacc-nonblocking:
	@set -e -o pipefail; mkdir -p '$(NONBLOCKING_RESULTS_DIR)'; status=0; for suite in $(SUITES); do \
		TF_ACC=1 go test -tags=nonblocking -count=1 -run "^TestNonBlockingAcceptance$$" -json -timeout=$(TEST_ACC_TIMEOUT) $(if $(TEST_ACC_PARALLEL),-parallel=$(TEST_ACC_PARALLEL)) ./coreweave/$$suite \
			| tee '$(NONBLOCKING_RESULTS_DIR)'/$$suite.json \
			| (node .github/acceptance-tests/test-output.mjs || { renderer_status=$$?; cat >/dev/null; exit $$renderer_status; }) || status=1; \
	done; exit $$status

.PHONY: debug fmt lint test testacc testacc-nonblocking testacc-sweep build install generate clean
