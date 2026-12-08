# One entry point for the whole repository. Run `make test` and `make lint`
# before calling anything done.

GO_MODULES := api lab

# The OpenAPI validator, pinned to one version so every machine checks the
# same rules. npx downloads it on first use and keeps it in npm's cache.
OPENAPI_LINT := npx --yes @redocly/cli@2.91.0 lint --config api/redocly.yaml

.PHONY: test lint fmt e2e

test:
	cd codec && cargo test
	@for m in $(GO_MODULES); do (cd $$m && go test ./...) || exit 1; done

lint:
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

fmt:
	cd codec && cargo fmt
	gofmt -w $(GO_MODULES)

e2e:
	./scripts/e2e.sh
