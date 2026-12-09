# linux-exec

A Go and gRPC client/server project for executing commands and processes on Linux with mTLS certificate support.

> **Free for All & Use at Your Own Risk:** This code is free for anyone to use, modify, and distribute, and is provided strictly **"as is"** without warranty of any kind. Executing shell commands or managing processes on a Linux host—especially over the network or with elevated (`sudo`/`root`) privileges—can cause system instability, data loss, or security exposure. Review all commands, configurations, and certificates carefully before running them, and run everything at your own risk.

## Prerequisites

* **Go** `1.26.2` or newer
* **`protoc`** with `protoc-gen-go` and `protoc-gen-go-grpc` (required for `make proto`)
* **OpenSSL** (required for `make certs` to generate local mTLS keypairs)
* **GCC / CGO** (required for CGO-enabled race tests such as `make race-native` and `make race-stress`)

## Key Dependencies

Direct modules in `go.mod`:
* `github.com/google/uuid` (`v1.6.0`)
* `google.golang.org/grpc` (`v1.81.1`)
* `google.golang.org/protobuf` (`v1.36.11`)

Transitive modules verified in `go.sum` include `go.opentelemetry.io/otel` (`v1.43.0`), `golang.org/x/net` (`v0.51.0`), `golang.org/x/sys` (`v0.42.0`), and `gonum.org/v1/gonum` (`v0.17.0`).

## Build & Test Steps

1. **Verify and tidy Go modules:**

   ```bash
   go mod tidy
   go mod verify
2. **Generate Protobuf and gRPC code:**
   ```bash
   make proto
   ```
   Generates Go and gRPC bindings from ./proto/api.proto into ./proto/api.

3. **Generate mTLS certificates (for local testing):**
   ```bash
   make certs
   ```
   Generates a self-signed CA and server/client keypairs in ./certs.
4. **Build the server and client binaries:**
   ```bash
   make build
   ```
   Compiles statically linked (CGO_ENABLED=0, -ldflags="-w -s") server and client binaries into ./bin/.
5. **Run tests and checks:**

   ```bash
   make test
   ```
   Additional Makefile targets include lint, race-native, race-pure, race-stress, test-all, and clean. (Remove the TODO section in Makefile before committing if you do not want those targets in your repository.)

## Usage
After running make build, run the compiled binaries from ./bin/:

```Bash
./bin/server
./bin/client
```
Pass any CLI flags, endpoints, or certificate paths supported by ./server and ./client for your setup. To remove generated binaries, protobuf files, and /tmp/jobs/*.log artifacts:
