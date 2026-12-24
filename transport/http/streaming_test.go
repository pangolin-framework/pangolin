package http_test

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

type noopUOW struct{}

func (noopUOW) Within(ctx context.Context, _ uow.Options, fn func(context.Context) error) error {
	return fn(ctx)
}
func (noopUOW) Current(context.Context) (uow.Scope, bool) { return nil, false }
func (noopUOW) AfterCommit(context.Context, func(context.Context, uow.Completion) error) error {
	return nil
}
func (noopUOW) AfterRollback(context.Context, func(context.Context, uow.Completion) error) error {
	return nil
}
func (noopUOW) AfterCompletion(context.Context, func(context.Context, uow.Completion) error) error {
	return nil
}

func newStreamingTestEndpoints(t *testing.T) *phttp.Endpoints {
	t.Helper()
	ep, err := phttp.NewEndpoints(phttp.EndpointConfig{
		Timeout:      2 * time.Second,
		MaxBodyBytes: 1 << 20,
		Manager:      noopUOW{},
		Authenticate: func(ctx context.Context, tok string) (context.Context, error) {
			if tok != "ok" {
				return nil, identity.ErrUnauthenticated
			}
			return ctx, nil
		},
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope:  func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		Authorize:     func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("NewEndpoints: %v", err)
	}
	return ep
}

func TestSSEEndpointAuthEventsAndShutdown(t *testing.T) {
	ep := newStreamingTestEndpoints(t)
	clk := clock.NewFake(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))

	sent := make(chan struct{})
	handler, err := phttp.SSEEndpoint(ep, phttp.SSEConfig{
		HeartbeatInterval: 10 * time.Second,
		WriteTimeout:      2 * time.Second,
		Clock:             clk,
		ShutdownEvent:     &phttp.SSEEvent{Event: "bye", Data: "draining"},
	}, func(ctx context.Context, _ phttp.QueryInput, s *phttp.SSEStream) error {
		if err := s.Send(phttp.SSEEvent{ID: "1", Event: "msg", Data: "line1\nline2", Retry: time.Second}); err != nil {
			close(sent)
			return err
		}
		if err := s.Send(phttp.SSEEvent{ID: "bad\nid", Data: "x"}); err == nil {
			t.Error("expected injection rejection")
		}
		close(sent)
		clk.Advance(10 * time.Second)
		// Wait for shutdown notification invoked under WorkGroup.
		<-ctx.Done()
		return nil
	}, phttp.WithPermission("stream.read"))
	if err != nil {
		t.Fatalf("SSEEndpoint: %v", err)
	}

	// Unauthenticated fails BEFORE 200.
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/events", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 before SSE headers, got %d", unauthRec.Code)
	}

	// Wrap with runtime.WorkGroup to exercise BeforeCancel shutdown event.
	wg := runtime.NewWorkGroup()
	part := phttp.NewServerParticipant(wg)
	wrapped := part.Wrap(handler)

	req := httptest.NewRequest(http.MethodGet, "/events", nil)
	req.Header.Set("Authorization", "Bearer ok")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		wrapped.ServeHTTP(rec, req)
	}()

	deadline := clock.EffectiveTimer(nil).NewTimer(2 * time.Second)
	defer deadline.Stop()
	select {
	case <-sent:
	case <-deadline.C():
		t.Fatal("timed out waiting for SSE frame")
	}
	part.Cancel()
	<-done

	body := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected SSE response code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(body, "id: 1\nevent: msg\nretry: 1000\ndata: line1\ndata: line2\n\n") {
		t.Fatalf("unexpected SSE payload: %q", body)
	}
	if !strings.Contains(body, "event: bye\ndata: draining\n\n") {
		t.Fatalf("expected shutdown event in SSE body: %q", body)
	}
}

func TestStreamUploadEndpoint(t *testing.T) {
	ep := newStreamingTestEndpoints(t)
	type uploadRes struct {
		Filename string `json:"filename"`
		Bytes    int    `json:"bytes"`
	}
	handler, err := phttp.StreamUploadEndpoint(ep, 64*1024, func(_ context.Context, mr *multipart.Reader, _ *http.Request) (uploadRes, error) {
		part, err := mr.NextPart()
		if err != nil {
			return uploadRes{}, err
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return uploadRes{}, err
		}
		return uploadRes{Filename: part.FileName(), Bytes: len(data)}, nil
	}, phttp.WithPermission("files.upload"))
	if err != nil {
		t.Fatalf("StreamUploadEndpoint: %v", err)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "hello.txt")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write([]byte("streaming-content"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/upload", &buf)
	req.Header.Set("Authorization", "Bearer ok")
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"filename":"hello.txt"`) || !strings.Contains(rec.Body.String(), `"bytes":17`) {
		t.Fatalf("upload resp code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Exceeding MaxBytesReader returns 413.
	var big bytes.Buffer
	bw := multipart.NewWriter(&big)
	bfw, _ := bw.CreateFormFile("file", "big.bin")
	_, _ = bfw.Write(bytes.Repeat([]byte("a"), 70*1024))
	_ = bw.Close()
	bigReq := httptest.NewRequest(http.MethodPost, "/upload", &big)
	bigReq.Header.Set("Authorization", "Bearer ok")
	bigReq.Header.Set("Content-Type", bw.FormDataContentType())
	bigRec := httptest.NewRecorder()
	handler.ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized upload, got %d body=%s", bigRec.Code, bigRec.Body.String())
	}
}

func TestStreamDownloadEndpoint(t *testing.T) {
	ep := newStreamingTestEndpoints(t)
	handler, err := phttp.StreamDownloadEndpoint(ep, 2*time.Second, func(_ context.Context, _ phttp.QueryInput) (phttp.StreamDownload, error) {
		payload := "hello streaming download"
		return phttp.StreamDownload{
			ContentType: "text/plain; charset=utf-8",
			Filename:    `../../evil\report"試.txt`,
			Size:        int64(len(payload)),
			Reader:      io.NopCloser(strings.NewReader(payload)),
		}, nil
	}, phttp.WithPermission("files.read"))
	if err != nil {
		t.Fatalf("StreamDownloadEndpoint: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/download", nil)
	req.Header.Set("Authorization", "Bearer ok")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello streaming download" {
		t.Fatalf("download code=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header: %v", rec.Header())
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, `attachment; filename="report_.txt"; filename*=UTF-8''report`) || strings.Contains(cd, "..") || strings.Contains(cd, `\`) {
		t.Fatalf("unsafe Content-Disposition: %q", cd)
	}
}
