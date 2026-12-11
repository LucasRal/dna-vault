# One entry point for the whole repository. Run `make test` and `make lint`
# before calling anything done.

GO_MODULES := api lab

# The OpenAPI validator, pinned to one version so every machine checks the
# same rules. npx downloads it on first use and keeps it in npm's cache.
OPENAPI_LINT := npx --yes @redocly/cli@2.91.0 lint --config api/redocly.yaml

.PHONY: test test-integration lint fmt e2e e2e-ui

# The portal's dependencies. This target is a real folder, so make runs
# `npm ci` only when it is missing or older than the lock file.
portal/node_modules: portal/package-lock.json
	cd portal && npm ci
	@touch portal/node_modules

test: portal/node_modules
	cd codec && cargo test
	@# The lab has one test that runs the real codec program, which cargo
	@# just built above. REQUIRE_CODEC makes that test fail, not skip, if the
	@# program is missing.
	@for m in $(GO_MODULES); do (cd $$m && REQUIRE_CODEC=1 go test ./...) || exit 1; done
	cd portal && npm test

# The tests that need a real PostgreSQL. This starts the one from Compose and
# points the tests at it; each test creates and drops its own database.
# The port comes from the same variable Compose uses (default 5432).
test-integration:
	docker compose up --detach --wait postgres
	cd api && TEST_DATABASE_URL="postgres://$${POSTGRES_USER:-dnavault}:$${POSTGRES_PASSWORD:-dnavault}@127.0.0.1:$${POSTGRES_PORT:-5432}/$${POSTGRES_DB:-dnavault}?sslmode=disable" \
		go test -count=1 ./internal/store/...

lint: portal/node_modules
	cd codec && cargo fmt --check
	cd codec && cargo clippy --all-targets -- -D warnings
	@for m in $(GO_MODULES); do (cd $$m && go vet ./...) || exit 1; done
	@unformatted="$$(gofmt -l $(GO_MODULES))"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt: these files need formatting (run make fmt):"; \
		echo "$$unformatted"; \
		exit 1; \
	fi
	$(OPENAPI_LINT) api/openapi.yaml
	@# The portal: the TypeScript compiler (types only, no output), then eslint.
	cd portal && npm run typecheck
	cd portal && npm run lint

fmt:
	cd codec && cargo fmt
	gofmt -w $(GO_MODULES)

e2e:
	./scripts/e2e.sh

# The same stack, checked through its two pages in a real browser.
e2e-ui: portal/node_modules
	./scripts/e2e-ui.sh
