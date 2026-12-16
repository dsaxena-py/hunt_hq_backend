.PHONY: run build db-up db-down tidy

run:
	go run ./cmd/server

build:
	go build -o bin/server ./cmd/server

db-up:
	docker compose up -d postgres

db-down:
	docker compose down

tidy:
	go mod tidy
