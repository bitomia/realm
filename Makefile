GO ?= go
GOLANGCI_LINT_PACKAGE ?= github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
TAGS ?= otel

ROOT:=$(realpath .)

ifeq ($(OS),Windows_NT)
	GIT_COMMIT := $(shell git rev-parse --short HEAD 2>nul || echo Unknown)
	GIT_TAG := $(shell git describe --tags --abbrev=0 2>nul || echo dev)
	RM = del
	MKDIR = if not exist "$(1)" mkdir "$(1)"
	SEP = \\
	BIN_DIR := $(ROOT)$(SEP)bin
	REALM_OUT := $(BIN_DIR)$(SEP)realm.exe
else
	GIT_COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo "Unknown Version")
	GIT_TAG := $(shell git describe --tags --abbrev=0 2>/dev/null || echo "dev")
	RM = rm -rf
	MKDIR = mkdir -p $(1)
	SEP = /
	BIN_DIR := $(ROOT)$(SEP)bin
	REALM_OUT := $(BIN_DIR)$(SEP)realm
endif

VERSION := $(GIT_TAG)-$(GIT_COMMIT)
NETPLANE_DIR := $(ROOT)/bin/netplane
NETPLANE_LIB_DIR ?= $(ROOT)/../netplane/target/x86_64-unknown-linux-musl/release
NETPLANE_INC_DIR ?= $(ROOT)/../netplane/bindings/cpp
EXT_LDFLAGS := -extldflags '-L$(NETPLANE_DIR) -lm'

.PHONY: all
all:
	@echo "Building $(VERSION)..."
	$(GO) build -C ./cmd/realm -o $(REALM_OUT) -mod=readonly -buildvcs=false -tags=$(TAGS) -ldflags="-X 'github.com/bitomia/realm/common/config.BuildGitCommit=$(GIT_COMMIT)' -X 'github.com/bitomia/realm/common/config.Version=$(GIT_TAG)'"

.PHONY: debug
debug:
	@echo "Building debug $(VERSION)..."
	$(GO) build -C ./cmd/realm -o $(REALM_OUT) -mod=readonly -buildvcs=false -tags=$(TAGS) -gcflags="all=-N -l" -ldflags="-X 'github.com/bitomia/realm/common/config.BuildGitCommit=$(GIT_COMMIT)' -X 'github.com/bitomia/realm/common/config.Version=$(GIT_TAG)'"

.PHONY: mesh
mesh: netplane
	@echo "Building $(VERSION)-mesh (static musl via zig)..."
	CC="zig cc -target x86_64-linux-musl" CGO_ENABLED=1 CGO_CFLAGS="-I$(NETPLANE_DIR)" CGO_LDFLAGS="-L$(NETPLANE_DIR)" $(GO) build -C ./cmd/realm -o $(REALM_OUT) -mod=readonly -buildvcs=false -tags=MESH,$(TAGS) -ldflags="-X 'github.com/bitomia/realm/common/config.BuildGitCommit=$(GIT_COMMIT)-mesh' -X 'github.com/bitomia/realm/common/config.Version=$(GIT_TAG)' -extldflags '-L$(NETPLANE_DIR) -lm -lunwind'"

.PHONY: netplane
netplane:
	@mkdir -p $(NETPLANE_DIR)
	@cp -f $(NETPLANE_LIB_DIR)/libnetplane_client.a $(NETPLANE_DIR)/libnetplane_client.a
	@cp -f $(NETPLANE_INC_DIR)/netplane.h $(NETPLANE_DIR)/netplane.h

.PHONY: tidy
tidy:
	$(GO) mod tidy

$(BIN_DIR):
	$(call MKDIR,$(BIN_DIR))

.PHONY: clean
clean:
	-$(RM) "$(REALM_OUT)"

.PHONY: lint
lint:
	$(GO) run $(GOLANGCI_LINT_PACKAGE) run --build-tags=$(TAGS) ./agent/...
	$(GO) run $(GOLANGCI_LINT_PACKAGE) run --build-tags=$(TAGS) ./clients/go/...
	$(GO) run $(GOLANGCI_LINT_PACKAGE) run --build-tags=$(TAGS) ./cmd/...
	$(GO) run $(GOLANGCI_LINT_PACKAGE) run --build-tags=$(TAGS) ./common/...
	$(GO) run $(GOLANGCI_LINT_PACKAGE) run --build-tags=$(TAGS) ./drivers/...
	$(GO) run $(GOLANGCI_LINT_PACKAGE) run --build-tags=$(TAGS) ./internal/...
	$(GO) run $(GOLANGCI_LINT_PACKAGE) run --build-tags=$(TAGS) ./mesh/...

.PHONY: fmt
fmt:
	$(GO) fmt ./agent/...
	$(GO) fmt ./cmd/...
	$(GO) fmt ./common/...
	$(GO) fmt ./drivers/...
	$(GO) fmt ./internal/...
	$(GO) fmt ./mesh/...

.PHONY: vet
vet:
	$(GO) vet -tags=$(TAGS) ./agent/...
	$(GO) vet -tags=$(TAGS) ./cmd/...
	$(GO) vet -tags=$(TAGS) ./common/...
	$(GO) vet -tags=$(TAGS) ./drivers/...
	$(GO) vet -tags=$(TAGS) ./internal/...
	$(GO) vet -tags=$(TAGS) ./mesh/...

.PHONY: install
install: all
	sudo install -C bin/realm /usr/local/bin

.PHONY: install-mesh
install-mesh: mesh
	sudo install -C bin/realm /usr/local/bin

.PHONY: test
test:
	$(GO) test -v -tags=$(TAGS) ./agent/...
	$(GO) test -v -tags=$(TAGS) ./clients/go/...
	$(GO) test -v -tags=$(TAGS) ./cmd/...
	$(GO) test -v -tags=$(TAGS) ./common/...
	$(GO) test -v -tags=$(TAGS) ./drivers/...
	$(GO) test -v -tags=$(TAGS) ./internal/...
	$(GO) test -v -tags=$(TAGS) ./mesh/...
