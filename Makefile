SHELL := /bin/bash

# Variables
BINARY_SERVER=server
BINARY_CLI=client
PKG_API_DIR=./proto/api
PROTO_DIR=./proto

GO=go
PROTOC=protoc

PRINT_BLUE=@printf '\033[34m%s\033[0m\n'
PRINT_GREEN=@printf '\033[32m%s\033[0m\n'
PRINT_RED=@printf '\033[31m%s\033[0m\n'

# Default target runs linting, tests, and builds everything securely
.PHONY: all
all: clean proto certs test-all build

# 1. Generate Protobuf and gRPC Go structures
.PHONY: proto
proto:
	@echo "🛠️  Generating Protobuf bindings..."
	@mkdir -p $(PKG_API_DIR)
	$(PROTOC) --proto_path=$(PROTO_DIR) \
		--go_out=$(PKG_API_DIR) --go_opt=paths=source_relative \
		--go-grpc_out=$(PKG_API_DIR) --go-grpc_opt=paths=source_relative \
		$(PROTO_DIR)/api.proto
	@echo "✅ Protobuf bindings generated successfully."

# 2. Compile Native Statically-Linked Binaries
.PHONY: build
build:
	@echo "🏗️  Compiling binaries statically..."
	@mkdir -p bin/
	# CGO_ENABLED=0 ensures static linking with zero external C-library dependency
	CGO_ENABLED=0 $(GO) build -ldflags="-w -s" -o bin/$(BINARY_SERVER) ./server/
	CGO_ENABLED=0 $(GO) build -ldflags="-w -s" -o bin/$(BINARY_CLI) ./client/
	@echo "🚀 Binaries successfully compiled to bin/"

# 3. Execute the Comprehensive Testing Suite Natively
.PHONY: test-all test lint race-native race-pure race-stress

test-all: test lint race-native race-pure race-stress

test:
	@echo "🧪 Running native tests concurrently with race detection..."
	# -race ensures thread safety across background tickers and log subscribers
	$(GO) test -v -race -timeout 30s ./...

## TODO: START In check in version remove this.
## lint: Install latest golangci-lint via correct endpoint and run static analysis
lint:
	$(PRINT_BLUE) "Upgrading/Installing latest golangci-lint release..."
	@curl -sSfL https://golangci-lint.run/install.sh | sh -s -- -b $(shell go env GOPATH)/bin
	$(PRINT_BLUE) "Running golangci-lint (checking copylocks, govet, context)..."
	$(shell go env GOPATH)/bin/golangci-lint run --enable-only=govet,errcheck,contextcheck ./...
	$(PRINT_GREEN) "Static concurrency checks passed."

## race-native: Run standard dynamic race detection (Requires CGO/GCC on Debian)
race-native:
	$(PRINT_BLUE) "Running native Go race detector (TSan)..."
	CGO_ENABLED=1 go test -race -v ./...

## race-pure: Install and run the pure-Go FastTrack race detector (CGO-free)
## race-pure: Build temporary pure-Go instrumented test binaries, run them, and auto-cleanup
race-pure:
	$(PRINT_BLUE) "Ensuring kolkov/racedetector tooling is installed..."
	@if ! command -v racedetector >/dev/null 2>&1; then \
		CGO_ENABLED=0 go install github.com/kolkov/racedetector/cmd/racedetector@latest; \
	fi
	
	$(PRINT_BLUE) "Compiling temporary instrumented test binaries..."
	@mkdir -p .tmp_test
	@# The trap statement ensures the .tmp_test directory is deleted even if execution fails or panics
	@trap 'rm -rf .tmp_test; echo "Temporary test binaries cleaned up."' EXIT; \
	echo "Building instrumented client test package..."; \
	CGO_ENABLED=0 $(shell go env GOPATH)/bin/racedetector build -o .tmp_test/client_test ./client/client.go; \
	echo "Building instrumented server test package..."; \
	CGO_ENABLED=0 $(shell go env GOPATH)/bin/racedetector build -o .tmp_test/server_test ./server/server.go; \
	\
	echo "Running tests against pure-Go instrumented code..."; \
	CGO_ENABLED=0 $(shell go env GOPATH)/bin/racedetector test ./...

## race-stress: Run intensive test cycling across varying CPU allocations to force race states
race-stress:
	$(PRINT_BLUE) "Stressing the Go scheduler to flush out edge cases..."
	$(PRINT_BLUE) "Running with 1 CPU core..."
	CGO_ENABLED=1 go test -race -count=20 -cpu=1 ./...
	$(PRINT_BLUE) "Running with 2 CPU cores..."
	CGO_ENABLED=1 go test -race -count=20 -cpu=2 ./...
	$(PRINT_BLUE) "Running with 4 CPU cores..."
	CGO_ENABLED=1 go test -race -count=20 -cpu=4 ./...
	$(PRINT_BLUE) "Running with 8 CPU cores..."
	CGO_ENABLED=1 go test -race -count=20 -cpu=8 ./...
	$(PRINT_GREEN) "Scheduler stress testing complete."
## TODO: START In check in version remove this.

# 4. Tidy Up and Verify Module Cache
.PHONY: tidy
tidy:
	@echo "🧹 Tidying up Go module definitions..."
	$(GO) mod tidy
	$(GO) mod verify

# 5. Safe System Hard Clean
.PHONY: clean
clean:
	@echo "🧼 Cleaning up build artifacts and temporary files..."
	@rm -rf bin/
	@rm -rf $(PKG_API_DIR)/*.go
	@rm -rf /tmp/jobs/*.log
	@echo "✨ Workspace is clean."

# Helper target to generate a local testing PKI if OpenSSL is preferred on host
.PHONY: certs
certs:
	@echo "🔑 Generating self-signed mock certificates for local development..."
	@mkdir -p certs

	# Generate CA
	@openssl req -x509 -newkey rsa:2048 -nodes -keyout certs/ca.key -sha256 -out certs/ca.crt -days 365 -subj "/CN=Linux-Exec-Root-CA" 2>/dev/null

	# Generate Server Keypair
	@openssl req -newkey rsa:2048 -nodes -keyout certs/server.key -out certs/server.csr -subj "/CN=127.0.0.1" 2>/dev/null
	@openssl x509 -req -in certs/server.csr -CA certs/ca.crt -CAkey certs/ca.key -CAcreateserial -out certs/server.crt -days 365 -sha256 -extfile <(echo "subjectAltName=DNS:localhost,IP:127.0.0.1") 2>/dev/null

	# Generate TrustedClient Keypair
	@openssl req -newkey rsa:2048 -nodes -keyout certs/client.key -out certs/client.csr -subj "/CN=trusted-client" 2>/dev/null
	@openssl x509 -req -in certs/client.csr -CA certs/ca.crt -CAkey certs/ca.key -CAcreateserial -out certs/client.crt -sha256 -days 365 2>/dev/null

	# Generate UntrustedClient Keypair
	@openssl req -newkey rsa:2048 -nodes -keyout certs/untrusted-client.key -out certs/untrusted-client.csr -subj "/CN=untrusted-client" 2>/dev/null
	@openssl x509 -req -in certs/untrusted-client.csr -CA certs/ca.crt -CAkey certs/ca.key -CAcreateserial -out certs/untrusted-client.crt -sha256 -days 365 2>/dev/null

	@rm certs/*.csr certs/*.srl

	@echo "🔒 Local mTLS keypairs generated under certs/ folder."