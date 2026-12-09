package worker

import (
	"context"
	"errors"
	"io"
	"log"
	"os/exec"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
)

type JobState int32

const (
	JobStateAccepted  JobState = 0
	JobStateRunning   JobState = 1
	JobStateCompleted JobState = 3
	JobStateStopped   JobState = 4
	JobStateFailed    JobState = 5
)

// Clean string mapping for the clients
func (s JobState) String() string {
	switch s {
	case JobStateAccepted:
		return "ACCEPTED"
	case JobStateRunning:
		return "RUNNING"
	case JobStateCompleted:
		return "COMPLETED"
	case JobStateStopped:
		return "STOPPED"
	case JobStateFailed:
		return "FAILED"
	default:
		return "UNKNOWN"
	}
}

// Job encapsulates the low-level OS process lifecycle and its log buffer.
type Job struct {
	sync.RWMutex
	ID          string
	State       JobState
	LogHistory  [][]byte
	Subscribers map[string]chan []byte // subscriberID -> streaming channel
	Cmd         *exec.Cmd
	Err         error
	ExitCode    int32
}

// NewJob initializes an execution container with allocated internal collections.
func NewJob() *Job {
	return &Job{
		ID:          uuid.New().String(),
		State:       JobStateAccepted,
		Subscribers: make(map[string]chan []byte),
		LogHistory:  make([][]byte, 0),
		ExitCode:    -1, // -1 signals that the process is just initiated.
	}
}

// Start fires off the underlying binary payload asynchronously and hooks into its I/O.
func (j *Job) Start(binaryPath string, args []string) error {
	cmd := exec.Command(binaryPath, args...)

	// merge stdout and stderr before creating the pipe
	cmd.Stderr = cmd.Stdout
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		log.Printf("[WORKER] [ERROR] Failed to get command output pipe for job %s: %v", j.ID, err)
		return err
	}

	if j.IsRunning() {
		return errors.New("job is already running")
	}

	j.Lock()

	j.State = JobStateRunning
	j.Cmd = cmd
	// Unlock is appropriate here because the job state is set and we go for the heavy work of running the actual command
	j.Unlock()

	if err := cmd.Start(); err != nil {
		log.Printf("[WORKER] [ERROR] Failed to start command for job %s: %v", j.ID, err)
		j.Lock()
		j.State = JobStateFailed
		j.Err = err
		j.Unlock()
		return err
	}

	// Spin off asynchronous stream worker so we don't block the caller.
	go j.readOutput(pipe)

	return nil
}

// Stop forces an active process terminate instantly.
func (j *Job) Stop(ctx context.Context) error {
	j.Lock()
	if !j.IsRunning() || j.Cmd == nil && j.Cmd.Process == nil {
		j.Unlock()
		return errors.New("job is not actively running")
	}
	j.State = JobStateStopped

	// Clone subscribers to safely close them outside the lock to prevent keeping the lock longer
	subscribersToClose := make(map[string]chan []byte, len(j.Subscribers))
	for id, ch := range j.Subscribers {
		subscribersToClose[id] = ch
		delete(j.Subscribers, id) // we can delete the subscriber here because we have the channels in the clone
	}
	j.Unlock()

	// close all subscriber channels immediately to unblock any waiting readers
	for _, ch := range subscribersToClose {
		select {
		// send a good bye message to the subscribers so they know the stream is ending due to a stop signal
		case ch <- []byte("Stream ended by stop signal. Good bye.\n"):
		default:
			log.Printf("[WORKER] [WARN] Subscriber channel full; skipping goodbye message for job %s", j.ID)
		}
		close(ch)
	}

	// Send an OS interrupt/kill signal directly to the underlying process
	if j.Cmd != nil && j.Cmd.Process != nil {
		err := j.Cmd.Process.Kill()
		if err != nil {
			log.Printf("[WORKER] [WARN] Failed to kill process for job %s: %v", j.ID, err)
			return err
		}
		log.Printf("[WORKER] [INFO] Sent kill signal to process for job %s", j.ID)
	}

	return nil
}

// Subscribe hooks a connection pipe into the live broadcast stream.
// It returns a snapshot of historical data and registers the channel for live logs.
func (j *Job) Subscribe(clientID string, bufferSize int) ([][]byte, chan []byte, error) {
	j.Lock()
	defer j.Unlock()

	// Take a clean snapshot copy of existing log buffers
	historySnapshot := make([][]byte, len(j.LogHistory))
	copy(historySnapshot, j.LogHistory)

	// Allocate and register channel for this client
	ch := make(chan []byte, bufferSize)
	j.Subscribers[clientID] = ch

	return historySnapshot, ch, nil
}

// Unsubscribe drops a streaming network link cleanly from our subscription matrix.
func (j *Job) Unsubscribe(clientID string) {
	j.Lock()
	defer j.Unlock()

	// before removing the subscriber, close the channel to unblock any waiting readers
	if ch, ok := j.Subscribers[clientID]; ok {
		// send a good bye message to the subscriber so they know the stream is ending
		ch <- []byte("Stream ended. Good bye.\n")
		close(ch)
	}
	delete(j.Subscribers, clientID)
}

// IsRunning is a simple function that returns true if the job is currently running.
// Avoiding lock here by using atomic operation so it is safe to call from any context.
func (j *Job) IsRunning() bool {
	return atomic.LoadInt32((*int32)(&j.State)) == int32(JobStateRunning)
}

func (j *Job) IsFailed() bool {
	return atomic.LoadInt32((*int32)(&j.State)) == int32(JobStateFailed)
}

// GetStateString returns the string representation for the client api
func (j *Job) GetStateString() string {
	state := atomic.LoadInt32((*int32)(&j.State))
	return JobState(state).String()
}

func (j *Job) readOutput(pipe io.ReadCloser) {
	defer func() {
		err := pipe.Close()
		if err != nil {
			log.Printf("[WORKER] [WARN] Failed to close pipe for job %s: %v", j.ID, err)
		}
	}()

	buffer := make([]byte, 4096)

	for {
		n, err := pipe.Read(buffer)
		if n > 0 {
			chunk := append([]byte(nil), buffer[:n]...)
			j.broadcast(chunk)
		}
		if err != nil {
			break // EOF or pipe closure caught
		}
	}

	// Capture process termination states cleanly
	err := j.Cmd.Wait()

	j.Lock()
	if j.Cmd.ProcessState != nil {
		j.ExitCode = int32(j.Cmd.ProcessState.ExitCode())
	} else if err != nil && j.Cmd.ProcessState == nil {
		j.ExitCode = -1
	}

	// Determine termination state signature
	if err != nil && j.ExitCode == -1 {
		j.State = JobStateStopped // Process was forcibly killed via Stop()
	} else if err != nil {
		j.State = JobStateFailed
		j.Err = err // Store the actual system error object
	} else {
		j.State = JobStateCompleted
	}

	// When the process ends then send a signal so that all current subscribers can be closed.
	// This is an edge case when a subscriber comes while the process was still running.
	for _, ch := range j.Subscribers {
		select {
		case ch <- []byte{}: // The "Process Ended" signal
		default:
			// Non-blocking protection safeguard
			log.Printf("[WORKER] [WARN] Client channel full during process exit signal. Dropping signal.")
		}
	}
	j.Unlock()

	log.Printf("[WORKER] [INFO] Job %s process concluded with state: %s, error: %v", j.ID, j.State, err)
}

func (j *Job) broadcast(chunk []byte) {
	j.Lock()
	defer j.Unlock()

	// Keep appending the chunks into the in-memory storage to serve future subscribers
	// NOTE: In a real system, we would likely want to have some retention policy here to prevent
	// unbounded memory growth. And maybe we could use the file system to store the historical logs
	// and periodically clean up with longer retention policies.
	j.LogHistory = append(j.LogHistory, chunk)

	// Send  chunks to subscribers
	for clientID, ch := range j.Subscribers {
		select {
		case ch <- chunk:
		default:
			log.Printf("[WORKER] [WARN] Client channel full. Dropping this chunk for client %s on job %s to prevent blocking.", clientID, j.ID)
		}
	}
}
