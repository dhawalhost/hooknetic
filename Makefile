.PHONY: run build test lint

run: ## Start the service. Settings come from the environment.
	go run ./cmd/server

build:
	go build -o bin/ ./cmd/server ./cmd/hookento

test: ## Needs TEST_DATABASE_URL, a Postgres database that can be emptied.
	go test -race ./...

lint:
	golangci-lint run ./...
