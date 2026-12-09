package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	pb "linuxexec.local/proto/api"
)

const (
	COMMAND_START  = "start"
	COMMAND_STOP   = "stop"
	COMMAND_STATUS = "status"
	COMMAND_STREAM = "stream"
)

func getTLSConfig(caCertPath, certPath, keyPath, serverName string) (*tls.Config, error) {
	caPEM, err := os.ReadFile(caCertPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read CA: %w", err)
	}
	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("failed to parse CA certificate")
	}

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load client keypair: %w", err)
	}

	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      caPool,
		MinVersion:   tls.VersionTLS13,
		ServerName:   serverName,
	}

	return tlsCfg, nil
}

func handleStartCommand(ctx context.Context, client pb.CommandExecutionClient, cmd *string, args []string) {
	fmt.Println("--- Starting command ---")
	startResp, err := client.Start(ctx, &pb.StartRequest{Executable: *cmd, Args: args})
	if err != nil {
		log.Fatalf("Start failed: %v", err)
	}
	fmt.Println("────────────────────────────────────────────────────────")
	fmt.Printf("JOB ID: %s\n", startResp.JobId)
	fmt.Printf("STATUS: %s\n", startResp.Status)
	fmt.Printf("EXECUTABLE: %s %v\n", *cmd, args)
	fmt.Println("────────────────────────────────────────────────────────")
}

func handleStatusCommand(ctx context.Context, client pb.CommandExecutionClient, jobID string) {
	fmt.Println("--- Checking status ---")
	statusResp, err := client.Status(ctx, &pb.StatusRequest{JobId: jobID})
	if err != nil {
		log.Fatalf("Status failed: %v", err)
	}
	fmt.Println("────────────────────────────────────────────────────────")
	fmt.Printf("JOB ID: %s\n", jobID)
	fmt.Printf("STATUS: %s\n", statusResp.State)
	fmt.Printf("EXIT CODE: %d\n", statusResp.ExitCode)
	fmt.Printf("ERROR: %s\n", statusResp.Error)
	fmt.Println("────────────────────────────────────────────────────────")
}

func handleStreamCommand(ctx context.Context, client pb.CommandExecutionClient, jobID string) {
	fmt.Println("--- Streaming logs ---")
	stream, err := client.Stream(ctx, &pb.StreamRequest{JobId: jobID})
	if err != nil {
		log.Fatalf("Stream failed: %v", err)
	}
	for {
		resp, err := stream.Recv()
		if err == io.EOF {
			log.Println("[INFO] Stream ended naturally by server.")
			break
		}
		if err != nil {
			log.Fatalf("Error receiving stream: %v", err)
		}
		fmt.Printf("%s\n", string(resp.Output))
	}
}

func handleStopCommand(ctx context.Context, client pb.CommandExecutionClient, jobID string) {
	fmt.Println("--- Stopping command ---")
	fmt.Println("────────────────────────────────────────────────────────")
	fmt.Printf("JOB ID: %s\n", jobID)
	_, err := client.Stop(ctx, &pb.StopRequest{JobId: jobID})
	if err != nil {
		fmt.Printf("ERROR: %v\n", err)
	}
	fmt.Println("────────────────────────────────────────────────────────")
}

func validateArgs(command string, cmd *string, jobID *string) error {
	switch command {
	case COMMAND_START:
		if *cmd == "" {
			return fmt.Errorf("the '-cmd' flag is required for 'start' subcommand (e.g., -cmd='/bin/ls')")
		}
	case COMMAND_STATUS, COMMAND_STREAM, COMMAND_STOP:
		if *jobID == "" {
			return fmt.Errorf("the '-jobid' flag is required for '%s' subcommand", command)
		}
	default:
		return fmt.Errorf("invalid subcommand: '%s'", command)
	}
	return nil
}

func printUsage() {
	fmt.Println("Usage: client <subcommand> [flags]")
	fmt.Println("\nAvailable Subcommands:")
	fmt.Println("  start     Execute a new background job binary/script")
	fmt.Println("  status    Query the real-time state and metrics of an active or completed job")
	fmt.Println("  stream    Establish a streaming link to follow process outputs")
	fmt.Println("  stop      Forcibly terminate a running process job")
	fmt.Println("\nGlobal Configuration Flags:")
	fmt.Println("  -server   gRPC server address (default: \"127.0.0.1\")")
	fmt.Println("  -port     gRPC server port (default: 9000)")
	fmt.Println("  -ca       Path to root CA certificate (default: \"../certs/ca.crt\")")
	fmt.Println("  -cert     Path to client mTLS certificate (default: \"../certs/client.crt\")")
	fmt.Println("  -key      Path to client mTLS private key (default: \"../certs/client.key\")")
	fmt.Println("\nTo view help and examples for a specific subcommand, run:")
	fmt.Println("  client <subcommand> -help")
}

func printSubcommandHelp(command string) {
	fmt.Printf("Help Guide for Subcommand: '%s'\n", command)
	fmt.Println("────────────────────────────────────────────────────────")
	switch command {
	case COMMAND_START:
		fmt.Println("Description: Spawns an executable process asynchronously inside the daemon worker node.")
		fmt.Println("\nRequired Flag:")
		fmt.Println("  -cmd string      Absolute path to the executable program to run")
		fmt.Println("\nExample Invocations:")
		fmt.Println("  ./client start -cmd=\"/usr/bin/top\" -server=127.0.0.1 -port=9000")
		fmt.Println("  ./client start -cmd=\"/bin/echo\" hello world")
	case COMMAND_STATUS:
		fmt.Println("Description: Collects execution status, process state, and completion exit codes.")
		fmt.Println("\nRequired Flag:")
		fmt.Println("  -jobid string    The unique UUID string returned from the initial 'start' response")
		fmt.Println("\nExample Invocation:")
		fmt.Println("  ./client status -jobid=\"550e8400-e29b-41d4-a716-446655440000\"")
	case COMMAND_STREAM:
		fmt.Println("Description: Attaches a streaming terminal listener to replay history and view continuous stdout/stderr output if the job is still running.")
		fmt.Println("\nRequired Flag:")
		fmt.Println("  -jobid string    The unique UUID string returned from the initial 'start' response")
		fmt.Println("\nExample Invocation:")
		fmt.Println("  ./client stream -jobid=\"550e8400-e29b-41d4-a716-446655440000\"")
	case COMMAND_STOP:
		fmt.Println("Description: Dispatches a SIGKILL interruption frame to immediately drop an active job worker process thread.")
		fmt.Println("\nRequired Flag:")
		fmt.Println("  -jobid string    The unique UUID string returned from the initial 'start' response")
		fmt.Println("\nExample Invocation:")
		fmt.Println("  ./client stop -jobid=\"550e8400-e29b-41d4-a716-446655440000\"")
	}
	fmt.Println("────────────────────────────────────────────────────────")
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	// Parse global flags and subcommand
	subCommand := os.Args[1]

	globalFlags := flag.NewFlagSet("global", flag.ExitOnError)
	serverAddr := globalFlags.String("server", "127.0.0.1", "gRPC server address")
	serverPort := globalFlags.Int("port", 9000, "gRPC server port")
	caCertFile := globalFlags.String("ca", "../certs/ca.crt", "Path to CA certificate")
	certFile := globalFlags.String("cert", "../certs/client.crt", "Path to mTLS client cert")
	keyFile := globalFlags.String("key", "../certs/client.key", "Path to mTLS client key")
	cmd := globalFlags.String("cmd", "", "Path to executable to execute")
	jobID := globalFlags.String("jobid", "", "Job ID")

	err := globalFlags.Parse(os.Args[2:])
	if err != nil {
		fmt.Printf("[ERROR] Failed to parse global flags: %v\n\n", err)
		printUsage()
		os.Exit(1)
	}

	args := globalFlags.Args()

	// Validate the user provided arguments based on the subcommand type before proceeding
	if err := validateArgs(subCommand, cmd, jobID); err != nil {
		fmt.Printf("[ERROR] %v\n\n", err)
		printUsage()
		os.Exit(1)
	}

	tlsConfig, err := getTLSConfig(*caCertFile, *certFile, *keyFile, *serverAddr)
	if err != nil {
		log.Fatalf("failed to set up TLS config: %v", err)
	}

	conn, err := grpc.NewClient(*serverAddr+":"+strconv.Itoa(*serverPort), grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
	if err != nil {
		log.Fatalf("failed to connect: %v", err)
	}
	defer func() {
		err := conn.Close()
		if err != nil {
			log.Printf("failed to close connection: %v", err)
		}
	}()

	client := pb.NewCommandExecutionClient(conn)

	// 2. Isolate contexts based on subcommand type
	switch subCommand {
	case COMMAND_START:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		handleStartCommand(ctx, client, cmd, args)

	case COMMAND_STATUS:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		handleStatusCommand(ctx, client, *jobID)

	case COMMAND_STREAM:
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		handleStreamCommand(ctx, client, *jobID)

	case COMMAND_STOP:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		handleStopCommand(ctx, client, *jobID)

	default:
		fmt.Printf("Invalid subcommand: %s\n\n", subCommand)
		printUsage()
		os.Exit(1)
	}
}
