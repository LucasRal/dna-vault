# One entry point for the whole repository. Run `make test` and `make lint`
# before calling anything done.

GO_MODULES := api lab

# The OpenAPI validator, pinned to one version so every machine checks the
# same rules. npx downloads it on first use and keeps it in npm's cache.
OPENAPI_LINT := npx --yes @redocly/cli@2.91.0 lint --config api/redocly.yaml

.PHONY: test test-integration lint fmt e2e e2e-ui demo demo-check images auth-up auth-down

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
	./scripts/name-check-test.sh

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
	@# Rule 6. Runs only if you have a .forbidden-words file (it is yours,
	@# and ignored by git); the words themselves are never printed.
	@if [ -f .forbidden-words ]; then ./scripts/name-check.sh; fi
	@# The production Compose file: resolved, not started.
	./scripts/check-prod-compose.sh
	@# The identity provider's profile in the local Compose file: same.
	./scripts/check-auth-compose.sh

fmt:
	cd codec && cargo fmt
	gofmt -w $(GO_MODULES)

e2e:
	./scripts/e2e.sh

# The same stack, checked through its two pages in a real browser.
e2e-ui: portal/node_modules
	./scripts/e2e-ui.sh

# Start the demo from nothing: this project's containers and volumes are
# removed first, so the platform and the vault are empty.
demo:
	./scripts/demo.sh

# The demo's dress rehearsal: start it as above, then play it once in a real
# browser against that same stack. The stack stays up, with the one package
# the rehearsal stored; run `make demo` again for an empty start.
demo-check: demo portal/node_modules
	./scripts/e2e-ui.sh --running

# Build the four images for both kinds of processor and push them to the
# registry, for docker-compose.prod.yml to pull.
#
#   make images IMAGE_PREFIX=ghcr.io/<owner>/dna-vault
#
# IMAGE_TAG defaults to the current git commit, so an image can always be
# traced back to the code it was built from; scripts/deploy.sh uses the same
# default. Log in to the registry first (docs/deploy.md).
#
# One tag then names two images, one per platform, behind a small index (a
# "manifest list"); each machine pulls the one for its own processor. That
# is why the same tag works on an Apple Silicon Mac and on a typical server.
IMAGE_TAG ?= $(shell git rev-parse --short HEAD)
PLATFORMS ?= linux/amd64,linux/arm64
# `make images PUSH=` builds everything without pushing, as a check.
PUSH ?= --push
BUILDX := docker buildx build --platform $(PLATFORMS) $(PUSH)

images:
	@test -n "$(IMAGE_PREFIX)" || { echo "Set IMAGE_PREFIX, for example: make images IMAGE_PREFIX=ghcr.io/<owner>/dna-vault"; exit 1; }
	$(BUILDX) -t $(IMAGE_PREFIX)-api:$(IMAGE_TAG) api
	$(BUILDX) -t $(IMAGE_PREFIX)-worker:$(IMAGE_TAG) -f api/Dockerfile.worker .
	$(BUILDX) -t $(IMAGE_PREFIX)-lab:$(IMAGE_TAG) -f lab/Dockerfile .
	$(BUILDX) -t $(IMAGE_PREFIX)-portal:$(IMAGE_TAG) portal
	@echo "Images at tag $(IMAGE_TAG): $(IMAGE_PREFIX)-{api,worker,lab,portal}"

# The identity provider (lesson 7.1). It is optional and separate: these two
# targets touch its four containers and nothing else.
AUTH_SERVICES = zitadel-proxy zitadel-login zitadel-api zitadel-postgres

# Naming the proxy is enough: Compose starts what it depends on. Without a
# service name, "--profile auth up" would start the whole vault as well.
auth-up:
	docker compose --profile auth up -d --wait zitadel-proxy
	@./scripts/auth-info.sh

# Stops and removes the containers. The volumes stay: the next auth-up finds
# the same users and settings. To start from nothing, see docs/learning/identity-notes.md.
auth-down:
	docker compose --profile auth rm --stop --force $(AUTH_SERVICES)
