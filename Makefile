# One entry point for the whole repository. Run `make test` and `make lint`
# before calling anything done.

GO_MODULES := api lab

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

fmt:
	cd codec && cargo fmt
	gofmt -w $(GO_MODULES)

e2e:
	./scripts/e2e.sh
