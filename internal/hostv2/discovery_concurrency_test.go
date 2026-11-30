package hostv2

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrentDiscoveryDoesNotExposeAnInvalidIntermediateSnapshot(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var open sync.Once
	unblock := func() { open.Do(func() { close(release) }) }
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == DiscoveryPath {
			if calls.Add(1) == 2 {
				close(entered)
				<-release
			}
			serveDiscovery(t, w, server.URL+"/accepted", false)
			return
		}
		if r.URL.Path == "/accepted/support" {
			_, _ = io.WriteString(w, `{"form":"https://forms.example/Widget/1.0.0/","supported":true,"operations":["create","read","update","delete"],"privateInputs":false}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	defer unblock()

	client := New(server.URL, "test-token", server.Client())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := client.Discover(ctx); err != nil {
		t.Fatal(err)
	}
	refresh := make(chan error, 1)
	go func() {
		_, err := client.Discover(ctx)
		refresh <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("second discovery never reached the fixture")
	}
	read := make(chan error, 1)
	go func() {
		_, err := client.GetSupport(ctx, "https://forms.example/Widget/1.0.0/")
		read <- err
	}()
	select {
	case err := <-read:
		t.Fatalf("API call observed an intermediate discovery snapshot: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	unblock()
	if err := <-refresh; err != nil {
		t.Fatal(err)
	}
	if err := <-read; err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryAtRootNeverPublishesAnotherSameOriginRoot(t *testing.T) {
	var discoveryCalls atomic.Int32
	var APIRequests atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != DiscoveryPath {
			APIRequests.Add(1)
			http.NotFound(w, r)
			return
		}
		base := "/accepted"
		if discoveryCalls.Add(1) > 1 {
			base = "/different"
		}
		serveDiscovery(t, w, server.URL+base, false)
	}))
	defer server.Close()

	client := New(server.URL, "test-token", server.Client())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := client.DiscoverAtRoot(ctx, server.URL+"/accepted"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.DiscoverAtRoot(ctx, server.URL+"/accepted"); err != ErrDiscoveryRootMismatch {
		t.Fatalf("unexpected result for mismatched API root: %v", err)
	}
	if _, err := client.GetSupport(ctx, "https://forms.example/Widget/1.0.0/"); err == nil || APIRequests.Load() != 0 {
		t.Fatalf("request traversed a rejected discovery, calls=%d err=%v", APIRequests.Load(), err)
	}
}
