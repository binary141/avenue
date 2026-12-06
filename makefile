tidy:
	go vet ./...
	go fmt ./...
	go mod tidy

up-d:
	docker compose up -d

up-d-build:
	docker compose up -d --build

down:
	docker compose down

run:
	go run .

lint:
	golangci-lint run

build-api:
	go build -o api ./

build-api-prod:
	go build -tags prod -o api ./

build-ui:
	npm run build-prod

build-image: build-ui
	docker build --target final -t binary141/avenue:latest .

reshard-blobs:
	go run ./cmd/reshard-blobs

reshard-blobs-dry-run:
	go run ./cmd/reshard-blobs -dry-run

deadcode:
	deadcode -filter="'$(go list ./... | grep -v "sdk" | tr '\n' '|')'" ./..
