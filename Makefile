.PHONY: build test dry-run unit-test lint image clean configs configs-snapshot

GINKGO = go run github.com/onsi/ginkgo/v2/ginkgo
LABEL_FILTER ?=
GOLANGCI_LINT = $(shell go env GOPATH)/bin/golangci-lint
ORG_REPO ?= ../org

configs:
	go run ./cmd/configgen resolve
	cp configs/component-deployments.yaml pkg/config/generated/component-deployments.yaml

configs-snapshot:
	go run ./cmd/configgen snapshot -org $(ORG_REPO)

build:
	$(GINKGO) build --tags E2Etests ./test/e2e/

test:
ifdef LABEL_FILTER
	$(GINKGO) run --tags E2Etests --label-filter="$(LABEL_FILTER)" --junit-report junit-report.xml -v ./test/e2e/
else
	$(GINKGO) run --tags E2Etests --junit-report junit-report.xml -v ./test/e2e/
endif

dry-run:
ifdef LABEL_FILTER
	$(GINKGO) run --tags E2Etests --label-filter="$(LABEL_FILTER)" --dry-run -v ./test/e2e/
else
	$(GINKGO) run --tags E2Etests --dry-run -v ./test/e2e/
endif

unit-test:
	go test -mod=mod ./pkg/...

lint:
	@which golangci-lint > /dev/null || go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest
	go vet --tags E2Etests ./...
	GOLANGCI_LINT_CACHE=/tmp/.golangci-lint-cache $(GOLANGCI_LINT) run --build-tags E2Etests --concurrency=1 --timeout=10m ./...

image:
	podman build -t rosa-e2e:latest -f Containerfile .

clean:
	rm -f test/e2e/e2e.test
	rm -f junit-report.xml

.PHONY: test-chai-skill chai-skill-dryrun

# Unit tests for the rosa-ci-health-report skill's collector (no network).
test-chai-skill:
	python3 -I -m unittest discover -s .claude/skills/rosa-ci-health-report/scripts -p 'test_*.py'

# Offline end-to-end dry run of the collector against the committed fixtures.
chai-skill-dryrun:
	python3 -I .claude/skills/rosa-ci-health-report/scripts/collect_history.py \
		--registry .claude/skills/rosa-ci-health-report/fixtures/mini-registry.yaml \
		--fixture-dir .claude/skills/rosa-ci-health-report/fixtures/prow-pages \
		--now 2026-12-02T12:00:00Z
