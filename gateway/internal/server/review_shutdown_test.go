package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/mcpservers"
)

// A listing started by a signed change is over when Shutdown returns, so it cannot write to a closed
// database.
func TestShutdownWaitsForTheCatalogueListing(t *testing.T) {
	asked := make(chan struct{}, 8)
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer slow.Close()
	defer close(release)
	s := probeServer(t, "/bin/false")
	var log strings.Builder
	s.audit = audit.New(&log)
	s.syncAfterChange(mcpservers.Full{Entry: mcpservers.Entry{ID: strings.Repeat("a", 32), Name: "slow", Transport: "http", URL: slow.URL}})
	<-asked
	s.Shutdown()
	if !strings.Contains(log.String(), "mcp_server_synced") {
		t.Fatal("Shutdown returned before the listing ended")
	}
}
