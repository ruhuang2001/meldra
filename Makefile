APP := meldra
DIST_DIR := dist
CHECK_DIR := .artifacts/checks
CHECK_SCRIPT ?= scripts/mcp-check.py
SCRIPT_TEST ?= scripts/check-scripts-test.py
E2E_WORKERS ?= 3
E2E_SLOW ?=
VERIFICATION_SCRIPTS := $(dir $(firstword $(MAKEFILE_LIST)))scripts
COMMENT_ENV := .artifacts/comment-lint-venv
COMMENT_PYTHON := $(COMMENT_ENV)/bin/python
COMMENT_REQUIREMENTS := $(VERIFICATION_SCRIPTS)/source-comments-requirements.txt
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
VERSION_LDFLAGS := -X main.version=$(VERSION)

.DEFAULT_GOAL := check

.PHONY: fmt vet test test-race build check check-fast check-staged check-local-ci release-check release-snapshot install-hooks clean comment-lint comment-lint-e2e comment-inventory

$(COMMENT_ENV)/.ready: $(COMMENT_REQUIREMENTS)
	uv venv --clear --python "$$(command -v python3)" "$(COMMENT_ENV)"
	uv pip sync --python "$(COMMENT_PYTHON)" "$(COMMENT_REQUIREMENTS)" >&2
	touch "$@"

comment-lint: $(COMMENT_ENV)/.ready
	"$(COMMENT_PYTHON)" "$(VERIFICATION_SCRIPTS)/source-comments.py" $(if $(COMMENT_BASE),--base-ref "$(COMMENT_BASE)")

comment-inventory: $(COMMENT_ENV)/.ready
	@"$(COMMENT_PYTHON)" "$(VERIFICATION_SCRIPTS)/source-comments.py" --inventory

comment-lint-e2e: comment-lint
	"$(COMMENT_PYTHON)" "$(VERIFICATION_SCRIPTS)/source-comments-e2e.py" --output "$(CHECK_DIR)/comment-lint.json"

ifeq ($(abspath $(firstword $(MAKEFILE_LIST))),$(abspath Makefile))
check check-fast: comment-lint-e2e
else ifneq ($(wildcard scripts/source-comments-baseline.json),)
check check-fast: comment-lint-e2e
endif

fmt:
	gofmt -w $$(go list -f '{{.Dir}}' ./...)

vet:
	go vet ./...

test:
	go test ./...

test-race:
	GORACE="$(GORACE) atexit_sleep_ms=0" go test -race ./...

build:
	mkdir -p $(DIST_DIR)
	go build -trimpath -ldflags "$(VERSION_LDFLAGS)" -o $(DIST_DIR)/$(APP) .

check check-fast:
	python3 -B "$(SCRIPT_TEST)"
	test -z "$$(gofmt -l $$(go list -f '{{.Dir}}' ./...))"
	go vet ./...
	go mod tidy -diff
	python3 "$(CHECK_SCRIPT)" --source-root "$(CURDIR)" --output-dir "$(CHECK_DIR)" --e2e-workers "$(E2E_WORKERS)" $(if $(filter check-fast,$@),--fast,$(if $(E2E_SLOW),--slow))
	$(if $(filter check,$@),CGO_ENABLED=0 go build -trimpath -ldflags "$(VERSION_LDFLAGS)" -o /dev/null .)

check-staged:
	python3 scripts/check-local-ci.py --quick

check-local-ci:
	python3 scripts/check-local-ci.py --staged

release-check:
	$(MAKE) -f "$(firstword $(MAKEFILE_LIST))" check E2E_SLOW=1
	go run github.com/goreleaser/goreleaser/v2@v2.14.0 check

release-snapshot:
	go run github.com/goreleaser/goreleaser/v2@v2.14.0 release --snapshot --clean

install-hooks:
	git config core.hooksPath .githooks
	@printf 'Git hooks enabled from .githooks\n'

clean:
	rm -rf $(DIST_DIR) $(CHECK_DIR)
