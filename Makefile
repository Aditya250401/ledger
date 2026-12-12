# Every docker command names the local Docker Desktop context explicitly, so the
# containers (and, later, the chaos harness that kills them) can never act on
# whatever context happens to be current.
DOCKER  := docker --context desktop-linux
COMPOSE := $(DOCKER) compose

# Integration tests run only when these are set; plain `go test ./...` skips them.
LEDGER_RUNTIME_DB_URL ?= postgres://ledger:ledger@127.0.0.1:55432/ledger?sslmode=disable
LEDGER_TOOL_DB_URL    ?= postgres://ledger:ledger@127.0.0.1:55433/toolsim?sslmode=disable
export LEDGER_RUNTIME_DB_URL LEDGER_TOOL_DB_URL

.PHONY: up down psql-runtime psql-tool test fmt vet check

up:
	$(COMPOSE) up --detach --wait

down:
	$(COMPOSE) down

# psql runs inside the containers, so its version always matches the server.
psql-runtime:
	$(COMPOSE) exec runtime-db psql -U ledger -d ledger

psql-tool:
	$(COMPOSE) exec tool-db psql -U ledger -d toolsim

test:
	go test -race ./...

fmt:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	go vet ./...

check: fmt vet test
