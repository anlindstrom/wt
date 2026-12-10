BIN := bin/wt
# The version stamp install.sh uses too, so `wt about` on a make build does
# not say dev.
LDFLAGS := $(shell scripts/ldflags.sh)

.PHONY: build test test-fast test-unit test-race test-mod lint json-docs bats check clean

build:
	go build -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/wt

test:
	go test -timeout 30m ./...

# The suite without the tests that guard on testing.Short(): docs/testing.md.
test-fast:
	go test -short -timeout 20m ./...

# The packages whose tests build no git repository.
UNIT := ./internal/config ./internal/find ./internal/naming ./internal/about \
	./internal/quarantine ./internal/gittest ./internal/superset ./schema \
	./internal/textwrap ./internal/jsonout ./internal/refpins ./internal/commands/testkit \
	./internal/atomicfile

test-unit:
	go test -short -timeout 5m $(UNIT)

# The suite under the race detector, as CI runs it.
test-race:
	go test -race -timeout 30m ./...

# The wt mod's own suite (mods/wt/tests), run by claude. Its fixtures are held
# to the schemas by go test, in internal/commands/testkit.
test-mod:
	claude plugin test mods/wt

# scripts/bats.sh kills a hung run after 10 minutes; BATS_DEADLINE changes it.
bats: build
	scripts/bats.sh test/

# The field tables of docs/json.md are generated from schema/*.json between
# its json-docs markers; the prose around them is hand-written.
json-docs:
	go run ./internal/tools/jsondocs

# The last two steps: no skip without a short guard or a //skip-ok: reason,
# and docs/json.md in step with schema/ (fix it with make json-docs).
lint:
	golangci-lint run
	go run ./internal/tools/checkskips
	go run ./internal/tools/jsondocs -check

check: lint test bats test-mod

clean:
	rm -rf bin
