package workbench

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestAcceptedJobOutlivesSubmittingHTTPRequest(t *testing.T) {
	s := testServer(t)
	requestContext := make(chan context.Context, 1)
	jobContext := make(chan context.Context, 1)
	release := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() { finish(); s.jobs.close() })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestContext <- r.Context()
		s.launch(w, "settings", func() error {
			ctx := s.operationContext()
			jobContext <- ctx
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-release:
				return nil
			}
		})
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("job submission failed: %d", response.StatusCode)
	}
	cancel()
	awaitContext := func(contexts <-chan context.Context) context.Context {
		t.Helper()
		select {
		case value := <-contexts:
			return value
		case <-time.After(3 * time.Second):
			t.Fatal("request or accepted job did not start")
			return nil
		}
	}
	acceptedRequest := awaitContext(requestContext)
	awaitJobSignal(t, acceptedRequest.Done())
	acceptedJob := awaitContext(jobContext)
	if err := acceptedJob.Err(); err != nil {
		t.Fatalf("request completion cancelled accepted job: %v", err)
	}
	if !s.jobs.snapshot().Running {
		t.Fatal("accepted job ended with request")
	}
	finish()
	state := awaitJobIdle(t, &s.jobs)
	if state.Error != "" || state.Message != "已完成" {
		t.Fatalf("independent job failed: %+v", state)
	}
}
