package http

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

const (
	defaultSSEHeartbeat    = 15 * time.Second
	defaultSSEWriteTimeout = 5 * time.Second
	downloadChunkBytes     = 32 * 1024
)

// SSEEvent represents one Server-Sent Event frame.
type SSEEvent struct {
	ID    string
	Event string
	Data  string
	Retry time.Duration
}

// SSEConfig configures SSEEndpoint heartbeat, write deadline, clock, and
// graceful shutdown event emission.
type SSEConfig struct {
	HeartbeatInterval time.Duration
	WriteTimeout      time.Duration
	Clock             clock.Clock
	ShutdownEvent     *SSEEvent
}

// SSEStream serializes writes to a Server-Sent Events response with bounded
// per-write deadlines.
type SSEStream struct {
	mu           sync.Mutex
	w            http.ResponseWriter
	rc           *http.ResponseController
	clk          clock.Clock
	writeTimeout time.Duration
	closed       bool
}

// Send writes and flushes one SSE event frame. CR/LF characters inside ID or
// Event are rejected to prevent frame injection.
func (s *SSEStream) Send(ev SSEEvent) error {
	if s == nil {
		return errors.New("stream closed")
	}
	if strings.ContainsAny(ev.ID, "\r\n") || strings.ContainsAny(ev.Event, "\r\n") {
		return ErrValidation
	}
	var b strings.Builder
	if ev.ID != "" {
		fmt.Fprintf(&b, "id: %s\n", ev.ID)
	}
	if ev.Event != "" {
		fmt.Fprintf(&b, "event: %s\n", ev.Event)
	}
	if ev.Retry > 0 {
		fmt.Fprintf(&b, "retry: %d\n", ev.Retry.Milliseconds())
	}
	if ev.Data == "" {
		b.WriteString("data:\n")
	} else {
		for _, line := range strings.Split(strings.ReplaceAll(ev.Data, "\r\n", "\n"), "\n") {
			fmt.Fprintf(&b, "data: %s\n", line)
		}
	}
	b.WriteByte('\n')
	return s.writeRaw(b.String())
}

func (s *SSEStream) comment(text string) error {
	clean := strings.NewReplacer("\r", " ", "\n", " ").Replace(text)
	return s.writeRaw(": " + clean + "\n\n")
}

func (s *SSEStream) writeRaw(frame string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("stream closed")
	}
	_ = s.rc.SetWriteDeadline(clock.Effective(s.clk).Now().Add(s.writeTimeout))
	if _, err := io.WriteString(s.w, frame); err != nil {
		return err
	}
	return s.rc.Flush()
}

func (s *SSEStream) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

// SSEEndpoint creates a read-only Server-Sent Events handler that runs full
// authentication/tenant/scope/entry authorization BEFORE sending 200 OK, checks
// that no UOW is active on entry, sends periodic heartbeats using
// clock.EffectiveTimer, and emits ShutdownEvent on runtime.BeforeCancel.
func SSEEndpoint(ep *Endpoints, cfg SSEConfig, streamFn func(context.Context, QueryInput, *SSEStream) error, opts ...EndpointOption) (http.Handler, error) {
	if streamFn == nil {
		return nil, uow.ErrOptionsInvalid
	}
	resolved, err := ep.buildOptionsFor(true, false, opts)
	if err != nil {
		return nil, err
	}
	heartbeat := cfg.HeartbeatInterval
	if heartbeat <= 0 {
		heartbeat = defaultSSEHeartbeat
	}
	writeTimeout := cfg.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = defaultSSEWriteTimeout
	}
	shutdownEvent := SSEEvent{Event: "shutdown", Data: "closing"}
	if cfg.ShutdownEvent != nil {
		shutdownEvent = *cfg.ShutdownEvent
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel, cloned, fail, ok := ep.admit(w, r, resolved)
		if !ok {
			if cancel != nil {
				cancel()
			}
			return
		}
		defer cancel()
		if _, exists := ep.config.Manager.Current(ctx); exists {
			fail(uow.ErrBusy)
			return
		}

		rc := http.NewResponseController(w)
		stream := &SSEStream{
			w:            w,
			rc:           rc,
			clk:          cfg.Clock,
			writeTimeout: writeTimeout,
		}
		defer stream.close()

		_ = runtime.BeforeCancel(ctx, func(context.Context) {
			_ = stream.Send(shutdownEvent)
		})

		hdr := w.Header()
		hdr.Set("Content-Type", "text/event-stream")
		hdr.Set("Cache-Control", "no-cache")
		hdr.Set("Connection", "keep-alive")
		hdr.Set("X-Accel-Buffering", "no")
		_ = rc.SetWriteDeadline(clock.Effective(cfg.Clock).Now().Add(writeTimeout))
		w.WriteHeader(http.StatusOK)
		_ = rc.Flush()

		tc := clock.EffectiveTimer(cfg.Clock)
		ticker := tc.NewTicker(heartbeat)
		hbDone := make(chan struct{})
		hbStop := make(chan struct{})
		go func() {
			defer close(hbDone)
			for {
				select {
				case <-hbStop:
					return
				case <-ctx.Done():
					return
				case <-ticker.C():
					if err := stream.comment("ping"); err != nil {
						return
					}
				}
			}
		}()
		defer func() {
			ticker.Stop()
			close(hbStop)
			<-hbDone
		}()

		_ = streamFn(ctx, QueryInput{Request: cloned}, stream)
	}), nil
}

// StreamUploadEndpoint builds a streaming multipart upload handler using
// http.MaxBytesReader and r.MultipartReader (never ParseMultipartForm).
// Authentication, tenant, scope, and entry authorization execute before reading
// any part, and no active UOW is permitted on entry.
func StreamUploadEndpoint[Res any](ep *Endpoints, maxBytes int64, handler func(context.Context, *multipart.Reader, *http.Request) (Res, error), opts ...EndpointOption) (http.Handler, error) {
	if handler == nil || maxBytes <= 0 {
		return nil, uow.ErrOptionsInvalid
	}
	resolved, err := ep.buildOptionsFor(false, false, opts)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel, cloned, fail, ok := ep.admit(w, r, resolved)
		if !ok {
			if cancel != nil {
				cancel()
			}
			return
		}
		defer cancel()
		if _, exists := ep.config.Manager.Current(ctx); exists {
			fail(uow.ErrBusy)
			return
		}
		if cloned.Body == nil {
			fail(NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation))
			return
		}
		cloned.Body = http.MaxBytesReader(w, cloned.Body, maxBytes)
		mr, err := cloned.MultipartReader()
		if err != nil {
			fail(NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation))
			return
		}
		res, err := handler(ctx, mr, cloned)
		if err != nil {
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				fail(ErrBodyTooLarge)
				return
			}
			fail(err)
			return
		}
		if resolved.status == http.StatusNoContent {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeResultWithStatus(w, cloned, resolved.status, res)
	}), nil
}

// StreamDownload describes a streaming file/binary response returned by
// StreamDownloadEndpoint.
type StreamDownload struct {
	ContentType string
	Filename    string
	Size        int64
	Reader      io.ReadCloser
	Clock       clock.Clock
}

func safeFilename(name string) string {
	// Split on both POSIX and Windows separators and drop control/quote bytes.
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == ';' {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." || out == ".." {
		return "download"
	}
	return out
}

func asciiFallbackFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' && r != ';' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if strings.Trim(out, "_") == "" {
		return "download"
	}
	return out
}

func contentDisposition(filename string) string {
	safe := safeFilename(filename)
	ascii := asciiFallbackFilename(safe)
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii, url.PathEscape(safe))
}

// StreamDownloadEndpoint builds a read-only streaming download handler with
// RFC 6266 Content-Disposition, X-Content-Type-Options: nosniff, and bounded
// per-chunk write deadlines.
func StreamDownloadEndpoint(ep *Endpoints, writeTimeout time.Duration, handler func(context.Context, QueryInput) (StreamDownload, error), opts ...EndpointOption) (http.Handler, error) {
	if handler == nil {
		return nil, uow.ErrOptionsInvalid
	}
	resolved, err := ep.buildOptionsFor(true, false, opts)
	if err != nil {
		return nil, err
	}
	if writeTimeout <= 0 {
		writeTimeout = defaultSSEWriteTimeout
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel, cloned, fail, ok := ep.admit(w, r, resolved)
		if !ok {
			if cancel != nil {
				cancel()
			}
			return
		}
		defer cancel()
		if _, exists := ep.config.Manager.Current(ctx); exists {
			fail(uow.ErrBusy)
			return
		}
		dl, err := handler(ctx, QueryInput{Request: cloned})
		if err != nil {
			fail(err)
			return
		}
		if dl.Reader == nil {
			fail(errors.New("INTERNAL"))
			return
		}
		defer func() { _ = dl.Reader.Close() }()

		ct := strings.TrimSpace(dl.ContentType)
		if ct == "" {
			ct = "application/octet-stream"
		}
		hdr := w.Header()
		hdr.Set("Content-Type", ct)
		hdr.Set("X-Content-Type-Options", "nosniff")
		hdr.Set("Content-Disposition", contentDisposition(dl.Filename))
		if dl.Size >= 0 {
			hdr.Set("Content-Length", fmt.Sprintf("%d", dl.Size))
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(clock.Effective(dl.Clock).Now().Add(writeTimeout))
		w.WriteHeader(http.StatusOK)

		buf := make([]byte, downloadChunkBytes)
		for {
			if ctx.Err() != nil {
				return
			}
			n, readErr := dl.Reader.Read(buf)
			if n > 0 {
				_ = rc.SetWriteDeadline(clock.Effective(dl.Clock).Now().Add(writeTimeout))
				if _, writeErr := w.Write(buf[:n]); writeErr != nil {
					return
				}
				_ = rc.Flush()
			}
			if readErr != nil {
				return
			}
		}
	}), nil
}
