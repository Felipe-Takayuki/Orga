.PHONY: build test vet fmt tidy run migrate backup docker up down logs ps clean check

APP := agente
BIN := bin/$(APP)

build:
	@mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BIN) ./cmd/agente

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

tidy:
	go mod tidy

check: fmt vet test

run:
	go run ./cmd/agente serve

migrate:
	go run ./cmd/agente migrate

backup:
	go run ./cmd/agente backup

docker:
	docker compose build

up:
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f --tail=100

ps:
	docker compose ps

clean:
	rm -rf bin
