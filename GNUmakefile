default: build

GO ?= go
# Pinned via go run so whatever golangci-lint is on PATH cannot disagree with CI.
GOLANGCI_LINT ?= $(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0

.PHONY: build install test testacc docs skill lint fmt

# Compile every package, then build the provider binary into the repo root
# (only the root package: tools/genskill is a main package too).
build:
	$(GO) build ./...
	$(GO) build -o . .

# Install into $(go env GOBIN) or $(go env GOPATH)/bin, the dev_overrides path.
install:
	$(GO) install .

# Unit tests. Provider tests drive the terraform CLI on PATH (>= 1.16.0).
test:
	$(GO) test ./... -count=1 -timeout 10m

# Acceptance tests (TF_ACC=1): need a container engine (Docker) and an EE image.
testacc:
	TF_ACC=1 $(GO) test ./internal/provider/ -run TestAcc -count=1 -v -timeout 60m

# Regenerate docs/ from the schema, examples/ and templates/ (never edit generated pages by hand),
# validate them, then render the agent skill .claude/skills/ansible-provider/SKILL.md from docs/.
docs:
	$(GO) run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs generate --provider-name ansible
	$(GO) run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs validate --provider-name ansible
	$(MAKE) skill

# Render .claude/skills/ansible-provider/SKILL.md from the generated docs/ pages.
skill:
	$(GO) run ./tools/genskill -docs docs -out .claude/skills/ansible-provider/SKILL.md

# go vet, golangci-lint (v2) and a gofmt check that fails on any unformatted file.
lint:
	$(GO) vet ./...
	$(GOLANGCI_LINT) run ./...
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

fmt:
	gofmt -w .
