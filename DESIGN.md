# Linux Executor

## 1. Introduction & Scope

### 1.1 Purpose
This document specifies the architecture and design for a secure, lightweight system designed to start, stop, monitor, 
and stream the logs of arbitrary Linux processes over an authenticated and authorized gRPC transport layer. 

### 1.2 Limitations and Constraints
In order to keep focus strictly on core concurrency, networking, and basic security, 
the project will enforce the following limitations and constraints:
* **Minimize Third-Party Dependencies:** To keep dependencies to a minimum, 
the project will use only Go Standard Library modules, Google `uuid`, and official `grpc` and `protobuf` packages. 
No external CLI frameworks or crypto utilities will be used.
* **In-Memory Cache:** Server memory tracks active and recent jobs. A server restart simply wipes out the jobs from memory.
* **No Clustering:** High Availability (HA) and multi-node server clustering is out of scope.
* **No Command Execution Restrictions (Allowlisting):** A production deployment of this service should not allow arbitrary command/executable execution. 
* **No Hard Cap on Concurrent Jobs:** To prevent resource exhaustion, in a production deployment, the server should 
enforce a hard cap (e.g., MaxJobs = 1000) on the number of jobs tracked at any given moment.
* **No Execution Timeouts:** The server will not enforce execution timeouts, so a single job can run indefinitely unless it is stopped by the user or the server shuts down.

---

## 2. Architecture & Component Flow

The system splits functionality across three distinct areas, communicating over long-lived multiplexed HTTP/2 network sockets.
* **`worker`:** The core component responsible for running user-requested Linux commands via `os/exec`, 
managing thread-safe process lifecycles, and streaming command execution logs.
* **`server` (Daemon):** A gRPC listener wrapping the worker library that also manages user authentication and authorization.
* **`cli` (Client):** A stateless command-line interface used by users to remotely execute commands, 
checking job status, stopping jobs, and streaming the command execution logs.

```text
┌──────────────┐  gRPC / mTLS (HTTP/2) ┌───────────────┐
│     cli      │ ────────────────────> │    server     │
└──────────────┘                       └───────┬───────┘
                                               │
                                               ▼
                                       ┌───────────────┐
                                       │     worker    │───────>(os/exec)
                                       └───────────────┘
```
## 3. Security Considerations
### 3.1 Mutual Transport Layer Security (mTLS)
The system enforces Mutual TLS (mTLS) over HTTP/2 using Go native crypto/tls and crypto/x509 packages.

* **TLS Configuration:** The client and server configure TLS with a 2048-bit RSA key and an SHA-256 certificate.

* **Cipher Enforcement:** The server sets a strict MinVersion: `tls.VersionTLS13` boundary to eliminate legacy
cipher suite vulnerabilities.

* **Cryptographic Identity & Authentication:** Authentication is mutually verified at the transport layer
by using bidirectional mTLS. The client authenticates the server by validating its certificate against a
trusted root authority. Simultaneously, the server enforces client authentication
using `tls.RequireAndVerifyClientCert` configuration, validating incoming client certificates
against the trusted Root CA.

### 3.2 Application-Level Security
The server implements additional application-level security measures to protect against various attack vectors.

* **Authorization:** A simple authorization is implemented at the application level by way of a hardcoded list of
authorized client Common Names (CNs). The CN is extracted from the client certificate and compared against the
list of allowed CNs. This ensures that only authorized clients can execute commands.

* **Underprivileged Execution:** The server is designed to run under an unprivileged user
account, meaning the server can be started with a user without root privileges.
This ensures an attacker cannot immediately compromise the entire host kernel as root.

## 4. Protocol Contract (API)
The contract between the client and server is defined via Protocol Buffers v3.

```proto
ssyntax = "proto3";

package api;

option go_package = "proto/api";

service CommandExecution {
  rpc Start(StartRequest) returns (StartResponse);
  rpc Stop(StopRequest) returns (StopResponse);
  rpc Status(StatusRequest) returns (StatusResponse);
  rpc Stream(StreamRequest) returns (stream StreamResponse);
}

message StartRequest {
  string executable = 1;
  repeated string args = 2;
}

message StartResponse {
  string job_id = 1;
  repeated string cmd = 2;
  string status = 3;
}

message StopRequest {
  string job_id = 1;
}

message StopResponse {
  bool success = 1;
  repeated string cmd = 2;
}

message StatusRequest {
  string job_id = 1;
}

message StatusResponse {
  string state = 1; // e.g., "ACCEPTED", "RUNNING", "COMPLETED", "FAILED", "STOPPED"
  repeated string cmd = 2;
  int32 exit_code = 3;
  string error = 4;
}

message StreamRequest {
  string job_id = 1;
}

message StreamResponse {
  bytes output = 1;
}
```
## 5. Implementation Details
### 5.1 Worker
The worker component is the main workhorse of the system responsible for executing and streaming the output of Linux commands:

* **Command Execution:** The worker uses the `os/exec` package to execute user-provided commands/executables.

* **Process Management:** The worker manages the lifecycle of a job, ensuring initialization, execution, and cleanup.

* **Thread Safety:** The worker ensures thread safety when managing job states and subscriber channels using mutex locks.

* **Output Storage:** The worker stores the output of the executed commands in memory to serve future subscribers.

* **Streaming:** The worker streams the output of the executed commands when subscribers connect.
It also supports late-joining subscribers to get the logs from the beginning, as well as live logs if the process is still running.
It uses Go channels to manage the streaming of logs to multiple subscribers concurrently.

* **Notifications:** There are various notifications for the worker to inform the subscribers about the state of the job (e.g., running, completed, failed).
For example, if another client stops a running job, then the streaming subscribers will receive a notification about it.

### 5.2 Server
The server implements a robust concurrency model to manage multiple simultaneous client requests and job executions without blocking:

* **Non-Blocking Initiation:** When Start is invoked, the server instantiates the job and initializes tracking states.
It calls the worker to start the job asynchronously and instantly returns the job ID to the client.

* **Ghost Connection Guard:** The streaming loop monitors `ctx.Done()`. If a client disconnects unexpectedly,
the server immediately unregisters the streaming channel and kills the loop, preventing severe goroutine memory leaks.

* **Running the Server:** The server accepts various command-line options to configure its behavior, such as server port, certificate, and key paths.
For testing purposes, the root CA, client, and server certificates are generated and placed in the `certs` directory.

* **--ca:** path to the root CA certificate file. Default "../certs/ca.crt"
* **--cert:** path to the client certificate file. Default "../certs/client.crt"
* **--key:** path to the client key file. Default "../certs/client.key"
* **--port:** port of the server. Default "9000"

```bash
# 1. Running the server with all the arguments:
$ ./server --ca ../certs/ca.crt --cert ../certs/server.crt --key ../certs/server.key --port 9000

# 2. Running the server with default arguments:
$ ./server
```

## 5.3 Client
Client requests are handled in a non-blocking, asynchronous manner to ensure the server remains responsive under load:

* **Start:** The client sends a Start request with the command and arguments.
The server responds immediately with a job ID representing the job, allowing the client to proceed
without waiting for command execution to complete.

* **Status Check:** The client can periodically check the status of a job using its job ID.

* **Stop:** The client can send a Stop request to terminate a running job.

* **Stream Logs:** The client can initiate a log streaming session to receive the command output.
Regardless of the job status (except for FAILED), the client will be able to stream logs from the very beginning.
If the job failed, the client will receive an error message indicating the failure reason instead of log chunks.

## 6. CLI User Experience (UX)
The client utilizes standard subcommand sub-routing patterns natively driven via the standard Go flag package,
mapping actions to explicit gRPC client endpoints. It implements robust error mapping,
catching gRPC status exceptions (e.g., `codes.Unavailable`, `codes.Unauthenticated`) and presenting them as clear,
human-readable terminal alerts rather than raw Go stack traces.

### 6.1 Command-Line Options
The client accepts various command-line options to configure its behavior, such as server address, port, certificate, and key paths.
For testing purposes, the root CA, client, and server certificates are generated and placed in the `certs` directory.

* **Subcommands:** The subcommand (e.g., "start", "stop", "status", "stream") is mandatory and must be the first argument.
* **--server:** address of the server. Default "127.0.0.1"
* **--port:** port of the server. Default "9000"
* **--ca:** path to the root CA certificate file. Default "../certs/ca.crt"
* **--cert:** path to the client certificate file. Default "../certs/client.crt"
* **--key:** path to the client key file. Default "../certs/client.key"
* **--cmd:** command to be executed followed by the command arguments. For example, "/usr/bin/ping" google.com -c 10
* **--help:** prints the usage message.

### 6.2 Sample Client Command-Line Usage

``` Bash
# 1. Spawning a background process with default arguments
$ ./client start --cmd "/usr/bin/ping" google.com -c 10
Job successfully scheduled on worker server.
────────────────────────────────────────────────────────
JOB ID:      a4f72c3d-88b1-4bb2-b5b4-f6551b3d6872
STATUS:      RUNNING
EXECUTABLE:  /usr/bin/ping [google.com -c 10]
────────────────────────────────────────────────────────

# 2. Spawning a background process
$ ./client start --server "127.0.0.1" --port 9000 --cert ../certs/client.crt --key ../certs/client.key --cmd "/usr/bin/ping" google.com -c 10
Job successfully scheduled on worker server.
────────────────────────────────────────────────────────
JOB ID:      a4f72c3d-88b1-4bb2-b5b4-f6551b3d6872
STATUS:      RUNNING
EXECUTABLE:  /usr/bin/ping [google.com -c 10]
────────────────────────────────────────────────────────

# 3. Reviewing job status
$ ./client status --server "127.0.0.1" --port 9000 --cert ../certs/client.crt --key ../certs/client.key --jobid "a4f72c3d-88b1-4bb2-b5b4-f6551b3d6872"
────────────────────────────────────────────────────────
JOB ID:      a4f72c3d-88b1-4bb2-b5b4-f6551b3d6872
EXECUTABLE: [/usr/bin/ping google.com -c 10]
STATUS:      COMPLETED
────────────────────────────────────────────────────────

# 4. Streaming raw log outputs
$ ./client stream --server "127.0.0.1" --port 9000 --cert ../certs/client.crt --key ../certs/client.key --jobid "a4f72c3d-88b1-4bb2-b5b4-f6551b3d6872"
PING google.com (142.250.190.46) 56(84) bytes of data.
64 bytes from lga25s79-in-f14.1e100.net: icmp_seq=1 ttl=116 time=11.2 ms
64 bytes from lga25s79-in-f14.1e100.net: icmp_seq=2 ttl=116 time=10.9 ms

# 5. Stopping a job
$ ./client stop --server "127.0.0.1" --port 9000 --cert ../certs/client.crt --key ../certs/client.key --jobid "a4f72c3d-88b1-4bb2-b5b4-f6551b3d6872"
────────────────────────────────────────────────────────
JOB ID:      a4f72c3d-88b1-4bb2-b5b4-f6551b3d6872
STATUS:      STOPPED
────────────────────────────────────────────────────────
```