package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"strconv"
	"sync"

	"linuxexec.local/worker"

	pb "linuxexec.local/proto/api"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
)

type server struct {
	pb.UnimplementedCommandExecutionServer
	mu sync.Mutex
	// In-memory job store. In a real system, this would likely be backed by a database.
	// Also, there should be some hard cap on how many jobs can be active at once.
	// For example, we could limit the number of active jobs to a fixed value, say 100 and this job store will work like a pool.
	jobs map[string]*worker.Job
}

func (s *server) UnaryInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	ctx, err := authenticateAndAuthorize(ctx)
	if err != nil {
		return nil, status.Errorf(codes.PermissionDenied, "unauthorized client")
	}

	log.Printf("[SERVER] [INFO] unary call %s from authenticated client: %s", info.FullMethod, getClientCN(ctx))
	return handler(ctx, req)
}

func (s *server) StreamInterceptor(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	ctx, err := authenticateAndAuthorize(ss.Context())
	if err != nil {
		return status.Errorf(codes.PermissionDenied, "unauthorized client")
	}
	log.Printf("[SERVER] [INFO] stream call %s from authenticated client: %s", info.FullMethod, getClientCN(ctx))
	return handler(srv, ss)
}

func (s *server) Start(ctx context.Context, req *pb.StartRequest) (*pb.StartResponse, error) {

	// NOTE: In a real system, for safety reason executable that the client requested perhaps should be in a allow list and would
	// be coming from some other system that enforces these types of lists and pushed down to this server.

	log.Printf("[SERVER] [INFO] Starting job for executable: %s with args: %v", req.Executable, req.Args)

	job := worker.NewJob()

	// add this job to the job storage before starting it to make sure it's discoverable when the client immediately queries for logs, status or tries to stop it.
	s.addJob(job)

	err := job.Start(req.Executable, req.Args)
	if err != nil {
		return &pb.StartResponse{JobId: job.ID, Status: job.GetStateString()}, err
	}

	return &pb.StartResponse{JobId: job.ID, Status: job.GetStateString()}, nil
}

func (s *server) Stop(ctx context.Context, req *pb.StopRequest) (*pb.StopResponse, error) {
	job, err := s.getJob(req.JobId)
	if err != nil {
		return nil, err
	}

	err = job.Stop(ctx)
	if err != nil {
		log.Printf("[SERVER] [ERROR] Failed to stop job %s: %v", req.JobId, err)
		return nil, err
	}

	return &pb.StopResponse{}, nil
}

func (s *server) Status(ctx context.Context, req *pb.StatusRequest) (*pb.StatusResponse, error) {
	job, err := s.getJob(req.JobId)
	if err != nil {
		return nil, err
	}

	resp := &pb.StatusResponse{
		State:    job.GetStateString(),
		ExitCode: job.ExitCode,
	}

	if job.Err != nil {
		resp.Error = job.Err.Error()
	}

	return resp, nil
}

func (s *server) Stream(req *pb.StreamRequest, stream pb.CommandExecution_StreamServer) error {
	job, err := s.getJob(req.JobId)
	if err != nil {
		return err
	}

	// if the job failed then simply tell the client about it
	if job.IsFailed() {
		chunk := fmt.Appendf(nil, "Job failed: %v", job.Err)
		if err := stream.Send(&pb.StreamResponse{Output: chunk}); err != nil {
			log.Printf("[SERVER] [WARN] Failed to send job failed message to client: %v", err)
			return nil
		}
		return status.Errorf(codes.Internal, "job failed: %v", job.Err)
	}

	clientID := genClientID()
	// Subscribe with a healthy buffer (e.g., 100 frames) to handle channel pressue in a typical execution
	historySnapshot, ch, err := job.Subscribe(clientID, 100)
	if err != nil {
		log.Printf("[SERVER] [ERROR] Failed to subscribe to job %s: %v", req.JobId, err)
		return err
	}
	defer job.Unsubscribe(clientID)

	// First send the data that was already available in the job's log history
	for _, chunk := range historySnapshot {
		if err := stream.Send(&pb.StreamResponse{Output: chunk}); err != nil {
			log.Printf("[SERVER] [WARN] Failed to send historical log to client %s: %v", clientID, err)
			return err
		}
	}

	if !job.IsRunning() {
		// The job is not running, so there won't be any live logs to send and
		// we don't need to look for live data anymore. We can just exit cleanly here.
		log.Printf("[SERVER] [INFO] Job %s already finished. Ending stream for client %s.", req.JobId, clientID)
		return nil
	}

	// Stream the live data
	for {
		select {
		// Consume real-time log chunks from the job fan-out
		case chunk, ok := <-ch:
			if !ok {
				// The channel was cleanly closed by the job's execution worker concluding
				log.Printf("[SERVER] [INFO] Job %s stream closed naturally for client %s", req.JobId, clientID)
				return nil
			}

			// This is a signal that the os process has completed.
			if len(chunk) == 0 {
				log.Printf("[SERVER] [INFO] Received completion signal. Closing stream for client %s.", clientID)
				return nil // Exits cleanly, client terminates with Exit 0
			}

			if err := stream.Send(&pb.StreamResponse{Output: chunk}); err != nil {
				log.Printf("[SERVER] [WARN] Failed to send live log chunk to client %s: %v", clientID, err)
				return err
			}

		// Handle early client disconnection (e.g., Ctrl+C or network drop)
		case <-stream.Context().Done():
			log.Printf("[SERVER] [INFO] Client %s closed connection early: %v", clientID, stream.Context().Err())
			return stream.Context().Err()
		}
	}
}

// addJob adds a new job to the server.
func (s *server) addJob(job *worker.Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs[job.ID] = job
}

// getJob retrieves a job by ID, returning an error if not found.
func (s *server) getJob(jobID string) (*worker.Job, error) {
	s.mu.Lock()
	job, ok := s.jobs[jobID]
	s.mu.Unlock()

	if !ok {
		return nil, status.Errorf(codes.NotFound, "job with ID %s not found", jobID)
	}
	return job, nil
}

// genClientID generates a unique client ID. In production system where the client certificates are
// issued by a trusted CA, the client ID can be derived from the certificate's subject or SAN fields.
// For this demo, we will just generate a random UUID as client ID.
func genClientID() string {
	return uuid.New().String()
}

func main() {
	globalFlags := flag.NewFlagSet("global", flag.ExitOnError)
	caCertFile := globalFlags.String("ca", "../certs/ca.crt", "Path to CA certificate")
	serverCertFile := globalFlags.String("cert", "../certs/server.crt", "Path to mTLS server certificate")
	serverKeyFile := globalFlags.String("key", "../certs/server.key", "Path to mTLS server	key")
	serverPort := globalFlags.Int("port", 9000, "Port for the gRPC server")

	log.Printf("[SERVER] [INFO] Starting gRPC server on port %d", *serverPort)

	tlsCfg, err := getTLSConfig(*caCertFile, *serverCertFile, *serverKeyFile)
	if err != nil {
		log.Fatalf("failed to set up TLS config: %v", err)
	}

	server := &server{
		jobs: make(map[string]*worker.Job),
	}
	grpcServer := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(tlsCfg)),
		grpc.UnaryInterceptor(server.UnaryInterceptor),
		grpc.StreamInterceptor(server.StreamInterceptor),
	)
	pb.RegisterCommandExecutionServer(grpcServer, server)

	listener, err := net.Listen("tcp", ":"+strconv.Itoa(*serverPort))
	if err != nil {
		log.Fatalf("failed to listen: %v", err)
	}

	log.Println("[SERVER] [INFO] gRPC server listening on :	" + strconv.Itoa(*serverPort))
	log.Fatal(grpcServer.Serve(listener))
}
