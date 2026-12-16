.DEFAULT_GOAL := help
GOBIN = $(CURDIR)/build/bin
DOCKER ?= docker
GO_VERSION := $(shell sed -n 's/^go //p' go.mod)

PACKAGE_NAME := github.com/0xPolygon/heimdall-v2
HTTPS_GIT := https://$(PACKAGE_NAME).git
# The image ships its own Go. GOTOOLCHAIN makes the release build with the go.mod version.
GOLANG_CROSS_VERSION ?= v1.27.3-7@sha256:91549420904aa33c337c1a7f80158fae9fb37e810ec6bb77abf0a65e87ff51a4
GOVULNCHECK_VERSION ?= v1.11.0

# Use the same checkout for the image and its tag.
DOCKER_TAG ?= $(shell git describe --tags --always)
# Left empty when git has no tag or no repository: the app then identifies the binary by its hash.
VERSION := $(patsubst v%,%,$(shell git describe --tags 2>/dev/null))
CMT_VERSION = $(shell go list -m github.com/cometbft/cometbft | sed 's:.* ::')
COSMOS_VERSION = $(shell go list -m github.com/cosmos/cosmos-sdk | sed 's:.* ::')
COMMIT := $(shell git rev-parse HEAD 2>/dev/null)

ldflags = -X github.com/0xPolygon/heimdall-v2/version.Name=heimdall \
		  -X github.com/0xPolygon/heimdall-v2/version.ServerName=heimdalld \
		  -X github.com/0xPolygon/heimdall-v2/version.Version=$(VERSION) \
		  -X github.com/0xPolygon/heimdall-v2/version.Commit=$(COMMIT) \
		  -X github.com/cosmos/cosmos-sdk/version.Name=heimdall \
		  -X github.com/cosmos/cosmos-sdk/version.ServerName=heimdalld \
		  -X github.com/cosmos/cosmos-sdk/version.Version=$(COSMOS_VERSION) \
		  -X github.com/cometbft/cometbft/version.TMCoreSemVer=$(CMT_VERSION)

BUILD_FLAGS = -ldflags '$(ldflags)'

COVERAGE_PKGS := ./app/...,./bridge/...,./client/...,./cmd/...,./common/...,./file/...,./helper/...,./sidetxs/...,./types/...,./version/...,./x/...

###############################################################################
###	                      Build, Test and Clean								###
###############################################################################

.PHONY: clean
clean:
	rm -rf build

.PHONY: install
install:
	env -u GOBIN go install $(BUILD_FLAGS) ./cmd/heimdalld

.PHONY: build
build:
	mkdir -p build
	go build $(BUILD_FLAGS) -o build/heimdalld ./cmd/heimdalld
	@echo "====================================================\n==================Build Successful==================\n===================================================="

.PHONY: build-arm
build-arm: clean
	mkdir -p build
	env CGO_ENABLED=1 GOOS=linux GOARCH=arm64 CC=aarch64-linux-gnu-gcc CXX=aarch64-linux-gnu-g++ go build $(BUILD_FLAGS) -o build/heimdalld ./cmd/heimdalld
	@echo "====================================================\n==================Build Successful==================\n===================================================="

TEST_PACKAGES ?= ./...
TEST_FLAGS ?= -count=1

.PHONY: test
test:
	go test $(TEST_FLAGS) $(TEST_PACKAGES)

.PHONY: test-coverage
test-coverage:
	@echo "Running tests with coverage..."
	@go test $(TEST_FLAGS) $(TEST_PACKAGES) \
		-coverprofile=coverage.tmp \
		-coverpkg=$(COVERAGE_PKGS)
	@echo "Filtering out generated files from coverage report..."
	@grep -Ev '(_mocks?|\.pb(\.gw)?|\.pulsar)\.go:|/(mocks|testutil)/' coverage.tmp > coverage.out
	@echo "\n=== Coverage Summary (excluding generated files) ==="
	@go tool cover -func=coverage.out -o coverage.tmp
	@tail -1 coverage.tmp
	@rm coverage.tmp
	@echo "\nFull coverage report saved to coverage.out"
	@echo "To view HTML report, run: go tool cover -html=coverage.out"

###############################################################################
###	                      Checks and Linters								###
###############################################################################

.PHONY: vulncheck
vulncheck:
	@go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

.PHONY: lint-deps
lint-deps:
	@./scripts/install-lint.sh

.PHONY: lint
# The pinned linter cannot type-check a standard library newer than the one it was built with.
lint: export GOTOOLCHAIN := go$(GO_VERSION)
lint: lint-deps
	@$(GOBIN)/golangci-lint run --config ./.golangci.yml $(if $(NEW_FROM_REV),--new-from-rev "$$NEW_FROM_REV")


###############################################################################
###                                Protobuf                                 ###
###############################################################################

protoImageName=ghcr.io/cosmos/proto-builder:0.14.0@sha256:93e2035b90e5780b4d56210a88ecb0afed881c7bb828285d4a61a897cebb54fb
protoImage=$(DOCKER) run --rm --user $(shell id -u):$(shell id -g) -e HOME=/tmp -v $(CURDIR):/workspace --workdir /workspace $(protoImageName)

proto-all: proto-format proto-lint proto-gen proto-swagger-gen

proto-gen:
	@echo "Generating Protobuf files"
	@$(protoImage) sh ./scripts/protocgen.sh

proto-format:
	@$(protoImage) find ./ -name "*.proto" -exec clang-format -i {} \;

proto-lint:
	@$(protoImage) buf lint --error-format=json

proto-check-breaking:
	@$(protoImage) buf breaking --against "$(HTTPS_GIT)#branch=develop"

proto-swagger-gen:
	@echo "Generating Protobuf Swagger"
	@$(protoImage) sh ./scripts/protoc-swagger-gen.sh

.PHONY: proto-all proto-gen proto-format proto-lint proto-check-breaking

.PHONY: mock mocks proto-swagger-gen
mocks: mock

mock:
	GOBIN=$(GOBIN) go install github.com/golang/mock/mockgen@v1.6.0
	$(GOBIN)/mockgen -source=x/bor/types/expected_keepers.go -destination=x/bor/testutil/expected_keepers_mocks.go  -package=testutil
	$(GOBIN)/mockgen -source=x/checkpoint/types/expected_keepers.go -destination=x/checkpoint/testutil/expected_keepers_mocks.go -package=testutil
	$(GOBIN)/mockgen -source=x/clerk/types/expected_keepers.go -destination=x/clerk/testutil/expected_keepers_mocks.go -package=testutil
	$(GOBIN)/mockgen -source=x/stake/types/expected_keepers.go -destination=x/stake/testutil/expected_keepers_mocks.go -package=testutil
	$(GOBIN)/mockgen -source=x/topup/types/expected_keepers.go -destination=x/topup/testutil/expected_keepers_mocks.go -package=testutil
	PATH="$(GOBIN):$$PATH" go generate ./helper
	GOBIN=$(GOBIN) go install github.com/vektra/mockery/v2@v2.53.6
	$(GOBIN)/mockery --name IContractCaller --dir ./helper  --output ./helper/mocks --filename=i_contract_caller.go


###############################################################################
###                                docker                                   ###
###############################################################################

.PHONY: docker build-docker push-docker
docker: build-docker

build-docker:
	docker build -t "0xpolygon/heimdall-v2:$(DOCKER_TAG)" -f Dockerfile .

push-docker:
	@echo Pushing docker tag image: $(DOCKER_TAG)
	docker push "0xpolygon/heimdall-v2:$(DOCKER_TAG)"

###############################################################################
###                                release                                  ###
###############################################################################

.PHONY: release-dry-run
release-dry-run:
	@docker run \
		--rm \
		--platform linux/amd64 \
		-e main=./cmd/heimdalld \
		-e CGO_ENABLED=1 \
		-e GOTOOLCHAIN=go$(GO_VERSION) \
		-v `pwd`:/go/src/$(PACKAGE_NAME) \
		-w /go/src/$(PACKAGE_NAME) \
		goreleaser/goreleaser-cross:${GOLANG_CROSS_VERSION} \
		--snapshot --clean --skip=publish,announce,docker

.PHONY: release
release:
	@docker run \
		--rm \
		--platform linux/amd64 \
		-e main=./cmd/heimdalld \
		-e CGO_ENABLED=1 \
		-e GOTOOLCHAIN=go$(GO_VERSION) \
		-e GITHUB_TOKEN \
		-e DOCKER_USERNAME \
		-e DOCKER_PASSWORD \
		-e SLACK_WEBHOOK \
		-v /var/run/docker.sock:/var/run/docker.sock \
		-v $(HOME)/.docker/config.json:/root/.docker/config.json:ro \
		-v `pwd`:/go/src/$(PACKAGE_NAME) \
		-w /go/src/$(PACKAGE_NAME) \
		goreleaser/goreleaser-cross:${GOLANG_CROSS_VERSION} \
		--clean --skip=validate

###############################################################################
###	                      			Help									###
###############################################################################

.PHONY: help
help:
	@echo "Available targets:"
	@echo "  help                  - List available targets."
	@echo "  install               - Install heimdalld with go install."
	@echo "  test-coverage         - Run tests and write coverage.out."
	@echo "  vulncheck             - Scan reachable Go dependencies."
	@echo "  proto-swagger-gen     - Generate Swagger documentation."
	@echo "  docker                - Alias for build-docker."
	@echo "  mocks                 - Alias for mock."
	@echo "  lint-deps           	- Install dependencies for GolangCI-Lint tool."
	@echo "  lint                	- Run the GolangCI-Lint tool on the codebase."
	@echo "  clean               	- Delete build folder."
	@echo "  build              	- Compiles the Heimdall binaries."
	@echo "  build-arm           	- Compiles the Heimdall binaries for ARM64 architecture."
	@echo "  test               	- Run tests (override TEST_PACKAGES to scope)."
	@echo "  mock                	- Generate mocks."
	@echo "  proto-all           	- Format, lint and generate proto files."
	@echo "  proto-lint        		- Lint proto files."
	@echo "  proto-format        	- Format proto files."
	@echo "  proto-gen           	- Generate proto files."
	@echo "  proto-check-breaking   - Check for breaking changes against develop."
	@echo "  build-docker        	- Build a Docker image for DOCKER_TAG."
	@echo "  push-docker         	- Push the Docker image for DOCKER_TAG."
	@echo "  release-dry-run     	- Build a release snapshot in the goreleaser-cross image, without publishing."
	@echo "  release             	- Execute the actual release process."
