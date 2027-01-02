# shiplog developer tasks. Needs Go, Bun, Docker and the GitHub CLI.
DB_CONTAINER := shiplog-pg
DB_PORT      := 55432
DB_URL       := postgres://shiplog@127.0.0.1:$(DB_PORT)/shiplog?sslmode=disable

.PHONY: db db-rm env dev-backend dev-frontend testsite test lint check

## Start the throwaway Postgres container (idempotent).
db:
	@docker start $(DB_CONTAINER) >/dev/null 2>&1 || docker run -d --name $(DB_CONTAINER) \
		-e POSTGRES_USER=shiplog -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_DB=shiplog \
		-p 127.0.0.1:$(DB_PORT):5432 postgres:17.7-bookworm >/dev/null
	@echo "Postgres on $(DB_URL)"

## Remove the Postgres container and its data.
db-rm:
	docker rm -f $(DB_CONTAINER)

## Write backend/.env with fresh random secrets (never overwrites).
env:
	@test ! -f backend/.env || { echo "backend/.env exists; delete it to regenerate"; exit 1; }
	@sed -e "s|^SHIPLOG_JWT_SECRET=$$|SHIPLOG_JWT_SECRET=$$(openssl rand -hex 32)|" \
	     -e "s|^SHIPLOG_COOKIE_SECRET=$$|SHIPLOG_COOKIE_SECRET=$$(openssl rand -hex 32)|" \
	     -e "s|^SHIPLOG_ENCRYPTION_KEY=$$|SHIPLOG_ENCRYPTION_KEY=$$(openssl rand -hex 32)|" \
	     .env.example > backend/.env
	@echo "wrote backend/.env"

## Run the API on :8080 (reads backend/.env).
dev-backend:
	cd backend && set -a && . ./.env && set +a && go run ./cmd/shiplog serve

## Run the Next app on :3000.
dev-frontend:
	cd frontend && bun install && bun run dev

## Test shop for the browser agent on 127.0.0.1:3999 (allow it with
## SHIPLOG_AGENT_ALLOW_HOSTS=127.0.0.1:3999).
testsite:
	cd backend && go run ./cmd/testsite

## All tests; DB tests use the shiplog-pg container.
test:
	cd backend && TEST_DATABASE_URL='$(DB_URL)' go test ./...
	cd frontend && bun run test

lint:
	cd backend && go vet ./... && test -z "$$(gofmt -l .)"
	cd frontend && bun run lint && bun run typecheck

check: lint test
