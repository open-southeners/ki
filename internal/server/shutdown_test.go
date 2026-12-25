package server

import (
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// A client may open a connection and never send a request (browsers and Go's
// HTTP client do). Stopping must not wait for it.
func TestStopDoesNotWaitForUnusedConnections(t *testing.T) {
	h := startCfg(t, testOpts{edge: true})
	for _, addr := range []string{h.srv.APIAddr(), h.srv.EdgeAPIAddr()} {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		// Connections are accepted in order, so an answered request means the
		// unused one was accepted too.
		resp, err := http.Get("http://" + addr + RPCPath)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	h.cancel()
	select {
	case <-h.done:
	case <-time.After(2 * time.Second):
		t.Fatal("still waiting for unused connections")
	}
	if h.err != nil {
		t.Fatalf("Serve: %v", h.err)
	}
}

func TestStopLetsRequestsFinish(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	h := startCfg(t, testOpts{http: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = w.Write([]byte("done"))
	})})
	type result struct {
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + h.srv.APIAddr() + "/slow")
		if err != nil {
			got <- result{err: err}
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		got <- result{string(b), err}
	}()
	<-started
	h.cancel()
	time.Sleep(100 * time.Millisecond) // let the shutdown begin
	close(release)
	if r := <-got; r.err != nil || r.body != "done" {
		t.Fatalf("got %q, %v", r.body, r.err)
	}
}
