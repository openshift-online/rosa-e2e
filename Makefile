.PHONY: build test dry-run unit-test skill-test skill-lint lint image clean configs configs-snapshot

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

# Unit tests for the .agents/skills/ tree (each skill's scripts/ suite).
# PyYAML is required by the rosa-ci-health-report collector tests.
skill-test:
	@python3 -c "import yaml" 2>/dev/null || { echo "PyYAML missing — python3 -m pip install PyYAML"; exit 1; }
	for d in .agents/skills/*/scripts; do \
		[ -d "$$d" ] || continue; \
		echo "==> $$d"; \
		(cd "$$d" && python3 -m unittest discover -p 'test_*.py') || exit 1; \
	done

# Lint the agent-skill tree with skillsaw (config: .skillsaw.yaml).
skill-lint:
	@command -v skillsaw >/dev/null || { echo "skillsaw missing — python3 -m pip install skillsaw==0.23.0"; exit 1; }
	skillsaw lint

lint:
	@which golangci-lint > /dev/null || go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest
	go vet --tags E2Etests ./...
	GOLANGCI_LINT_CACHE=/tmp/.golangci-lint-cache $(GOLANGCI_LINT) run --build-tags E2Etests --concurrency=1 --timeout=10m ./...

image:
	podman build -t rosa-e2e:latest -f Containerfile .

clean:
	rm -f test/e2e/e2e.test
	rm -f junit-report.xml
