.DEFAULT_GOAL := help
.PHONY: help hooks hooks-run build test fmt vet lint check generate

help: ## Show available targets
	@awk 'BEGIN { print "Targets:" } /^[a-z-]+: ## / { sub(/: ## /, "|"); split($$0, a, /\|/); printf "  %-12s %s\n", a[1], a[2] }' $(MAKEFILE_LIST)

hooks: ## Install Git hooks using the module-pinned Lefthook
	go tool lefthook install

hooks-run: ## Run pre-commit checks on staged files
	go tool lefthook run pre-commit

build: ## Build the tasksmith binary
	go build -o tasksmith ./cmd/tasksmith

test: ## Run all tests without caching
	go test -count=1 ./...

fmt: ## Format Go files in place
	gofmt -w .

vet: ## Vet all Go packages
	go vet ./...

lint: ## Lint all Go packages
	golangci-lint run ./...

check: ## Apply Go fixes, check formatting, vet, lint, and test
	go fix ./...
	@files=$$(gofmt -l .) || exit $$?; if [ -n "$$files" ]; then printf 'Run gofmt on:\n%s\n' "$$files"; exit 1; fi
	$(MAKE) vet
	$(MAKE) lint
	$(MAKE) test

generate: ## Regenerate tool schemas and other generated code
	go generate ./...
