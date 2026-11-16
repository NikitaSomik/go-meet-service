.DEFAULT_GOAL := help
.PHONY: help build up up-with-monolith down logs fmt check-fmt vet lint vuln test verify-fast verify

GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
GOVULNCHECK   := go run golang.org/x/vuln/cmd/govulncheck@v1.9.0

TEST_DATABASE_URL ?= postgres://meet:secret@127.0.0.1:5433/meet?sslmode=disable

## —— Docker ——————————————————————————————————————
build:          ## Rebuild the Meet image
	docker compose build

up:             ## Start Meet, PostgreSQL and LiveKit
	docker compose up -d --wait

up-with-monolith: ## Start them on the monolith's network, behind its nginx; the monolith first
	docker compose -f compose.yaml -f compose.monolith.yaml up -d --wait

down:           ## Stop the containers
	docker compose down

logs:           ## Follow the containers' logs
	docker compose logs -f

## —— Checks ——————————————————————————————————————
fmt:            ## Format the code
	gofmt -w .

check-fmt:      ## Fail on code that gofmt would change
	@unformatted=$$(gofmt -l .); if [ -n "$$unformatted" ]; then echo "$$unformatted"; echo "Run 'make fmt'."; exit 1; fi

vet:            ## Run go vet
	go vet ./...

lint:           ## Run golangci-lint (LINT_FLAGS=--new-from-rev=origin/main for new code only)
	$(GOLANGCI_LINT) run $(LINT_FLAGS)

vuln:           ## Check the dependencies for known vulnerabilities
	$(GOVULNCHECK) ./...

test:           ## Run the tests with the race detector; needs the database of `make up`
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race ./...

verify-fast:    ## Quick checks over what this branch changed
	bin/verify-fast

verify:         ## Everything CI runs
verify: check-fmt vet lint vuln test

## —— Help ————————————————————————————————————————
help:           ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*##' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'
