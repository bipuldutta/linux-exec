package worker

import (
	"bytes"
	"testing"
)

// TestBroadcast_HealthyClient verifies that a normal subscriber receives log chunks
func TestBroadcast_HealthyClient(t *testing.T) {
	job := &Job{
		ID:          "test-job-healthy",
		State:       JobStateRunning,
		LogHistory:  make([][]byte, 0),
		Subscribers: make(map[string]chan []byte),
	}

	// 2. Register a healthy subscriber with an adequate buffer
	clientChan := make(chan []byte, 10)
	job.Subscribers["client-1"] = clientChan

	// 3. Fire the broadcast
	testData := []byte("hello world")
	job.broadcast(testData)

	// 4. Assertions
	// Check if history caught the append
	if len(job.LogHistory) != 1 {
		t.Fatalf("expected LogHistory length of 1, got %d", len(job.LogHistory))
	}
	if !bytes.Equal(job.LogHistory[0], testData) {
		t.Errorf("expected history to contain %q, got %q", testData, job.LogHistory[0])
	}

	// Check if data was delivered into the channel
	select {
	case receivedData := <-clientChan:
		if !bytes.Equal(receivedData, testData) {
			t.Errorf("expected channel data %q, got %q", testData, receivedData)
		}
	default:
		t.Error("expected to read data from client channel, but it was empty or blocked")
	}
}
