default: build

GO ?= go
# The one place the golangci-lint version is set. CI (.github/workflows/ci.yml) and .build.ps1 read
# this line, so keep it as `GOLANGCI_LINT_VERSION := vX.Y.Z` on one line. It must run on the Go
# version in go.mod: v2.13.0 and later need Go 1.26, v2.12.x needs 1.25.0
# (https://proxy.golang.org/github.com/golangci/golangci-lint/v2/@v/v2.12.2.mod).
GOLANGCI_LINT_VERSION := v2.12.2
# Pinned via go run so whatever golangci-lint is on PATH cannot disagree with CI.
GOLANGCI_LINT ?= $(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
# test, testacc: the go test -run pattern (make test RUN=TestFoo, make testacc RUN=TestAccFoo).
# Empty by default: test runs every test, testacc falls back to TestAcc.
RUN ?=
# eeimage, harness: the tag for the test EE image.
EE_IMAGE_TAG ?= tfansible-test-ee:dev

.PHONY: build install test testacc docs skill lint fmt sdk eeimage harness

# Compile every package, then build the provider binary into the repo root
# (only the root package: tools/genskill is a main package too).
build:
	$(GO) build ./...
	$(GO) build -o . .

# Install into $(go env GOBIN) or $(go env GOPATH)/bin, the dev_overrides path.
install:
	$(GO) install .

# Unit tests. Provider tests drive the terraform CLI on PATH (>= 1.16.0). RUN applies to the root
# module only, not to sdk (as with Invoke-Build Test -Run).
test: sdk
	$(GO) test ./... $(if $(RUN),-run '$(RUN)') -count=1 -timeout 10m

# Acceptance tests (TF_ACC=1): need a container engine (Docker) and an EE image.
testacc:
	TF_ACC=1 $(GO) test ./internal/provider/ -run '$(or $(RUN),TestAcc)' -count=1 -v -timeout 60m

# The public sdk/ module (its own go.mod, joined through go.work): go vet, golangci-lint with the
# root .golangci.yml, unit tests, then TestSchemaDrift on its own so schema/ drift is visible.
# The root module's ./... does not reach into sdk/. lint and test depend on it.
sdk:
	$(GO) -C sdk vet ./...
	$(GO) -C sdk run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run --config ../.golangci.yml ./...
	$(GO) -C sdk test ./... -count=1
	$(GO) -C sdk test ./internal/schemagen -run TestSchemaDrift -count=1 -v

# Build the test EE image from internal/lineage/plugin/testee/Containerfile (context
# internal/lineage, plus the tfansible.harness collection as the BuildKit named context harness).
# Opt-in; pass the tag to testacc through ANSIBLE_E2E_IMAGE.
eeimage:
	docker build -f internal/lineage/plugin/testee/Containerfile --build-context harness=collections/ansible_collections/tfansible/harness -t $(EE_IMAGE_TAG) internal/lineage

# Unit tests and the smoke playbook for the tfansible.harness collection, inside the test EE image
# (build it with eeimage). The collection is mounted read-only; ansible-test is not run (it needs
# network). pwd -W gives Docker Desktop a C:/ path under Git Bash, and MSYS_NO_PATHCONV=1 keeps
# the container paths intact there.
HARNESS_DIR := $(shell pwd -W 2>/dev/null || pwd)/collections/ansible_collections/tfansible/harness
HARNESS_RUN = MSYS_NO_PATHCONV=1 docker run --rm -e PYTHONDONTWRITEBYTECODE=1 \
	-v "$(HARNESS_DIR):/c/ansible_collections/tfansible/harness:ro" -w /tmp
harness:
	$(HARNESS_RUN) -e PYTHONPATH=/c --entrypoint python $(EE_IMAGE_TAG) \
		-m unittest -v ansible_collections.tfansible.harness.tests.unit.plugins.action.test_spawn
	$(HARNESS_RUN) -e ANSIBLE_COLLECTIONS_PATH=/c --entrypoint ansible-playbook $(EE_IMAGE_TAG) \
		/c/ansible_collections/tfansible/harness/tests/smoke/spawn.yml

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
lint: sdk
	$(GO) vet ./...
	$(GOLANGCI_LINT) run ./...
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

fmt:
	gofmt -w .
