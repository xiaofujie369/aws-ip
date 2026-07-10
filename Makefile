.PHONY: test lint build compose
test:
	cd backend && go test ./...
	cd probe-agent && go test ./...
lint:
	cd backend && go vet ./...
	cd probe-agent && go vet ./...
	cd frontend && npm run lint
build:
	cd backend && go build ./cmd/awsair
	cd probe-agent && go build ./cmd/awsair-probe
	cd frontend && npm run build
compose:
	docker compose config
	docker compose build
