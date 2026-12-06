package s3

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"github.com/pangolin-framework/pangolin/platform/blob"
)

type fakeS3Transport struct {
	mu               sync.Mutex
	buckets          map[string]bool
	objects          map[string][]byte
	forceStatus      int
	forceBody        string
	lastCreateBucket string
}

func newFakeS3Transport() *fakeS3Transport {
	return &fakeS3Transport{
		buckets: map[string]bool{},
		objects: map[string][]byte{},
	}
}

func (f *fakeS3Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.forceStatus != 0 {
		code := f.forceStatus
		body := f.forceBody
		return &http.Response{
			StatusCode: code,
			Header:     http.Header{"Content-Type": []string{"application/xml"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}
	trimmed := strings.TrimPrefix(req.URL.Path, "/")
	parts := strings.SplitN(trimmed, "/", 2)
	bucket := parts[0]
	key := ""
	if len(parts) == 2 {
		key = parts[1]
	}

	resp := func(code int, body string) *http.Response {
		return &http.Response{
			StatusCode: code,
			Header:     http.Header{"Content-Type": []string{"application/xml"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}
	}

	if key == "" {
		switch req.Method {
		case http.MethodHead:
			if f.buckets[bucket] {
				return resp(http.StatusOK, ""), nil
			}
			return resp(http.StatusNotFound, ""), nil
		case http.MethodPut:
			if req.Body != nil {
				b, _ := io.ReadAll(req.Body)
				f.lastCreateBucket = string(b)
			} else {
				f.lastCreateBucket = ""
			}
			if f.buckets[bucket] {
				return resp(http.StatusConflict, `<Error><Code>BucketAlreadyOwnedByYou</Code><Message>owned</Message></Error>`), nil
			}
			f.buckets[bucket] = true
			return resp(http.StatusOK, ""), nil
		}
	}

	full := bucket + "/" + key
	switch req.Method {
	case http.MethodPut:
		var data []byte
		if req.Body != nil {
			data, _ = io.ReadAll(req.Body)
		}
		f.objects[full] = data
		return resp(http.StatusOK, ""), nil
	case http.MethodGet:
		data, ok := f.objects[full]
		if !ok {
			return resp(http.StatusNotFound, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`), nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
			Body:       io.NopCloser(bytes.NewReader(data)),
			Request:    req,
		}, nil
	case http.MethodHead:
		if _, ok := f.objects[full]; !ok {
			return resp(http.StatusNotFound, ""), nil
		}
		return resp(http.StatusOK, ""), nil
	case http.MethodDelete:
		if _, ok := f.objects[full]; !ok {
			return resp(http.StatusNotFound, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`), nil
		}
		delete(f.objects, full)
		return resp(http.StatusNoContent, ""), nil
	}
	return resp(http.StatusBadRequest, ""), nil
}

type staticAPIError struct{ code string }

func (e staticAPIError) Error() string                 { return e.code }
func (e staticAPIError) ErrorCode() string             { return e.code }
func (e staticAPIError) ErrorMessage() string          { return e.code }
func (e staticAPIError) ErrorFault() smithy.ErrorFault { return smithy.FaultClient }

func TestHermeticS3ProviderUnitCoverage(t *testing.T) {
	tr := newFakeS3Transport()
	prov, err := New(Config{
		Endpoint:        "http://s3.local.test",
		Bucket:          "my-bucket",
		KeyPrefix:       "/pref/",
		AccessKeyID:     "ak",
		SecretAccessKey: "sk",
		UsePathStyle:    true,
		HTTPClient:      &http.Client{Transport: tr},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Validation errors.
	if err := prov.EnsureBucket(nil); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if err := prov.Put(nil, "a", bytes.NewBufferString("x"), 1, ""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if err := prov.Put(ctx, "", bytes.NewBufferString("x"), 1, ""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if err := prov.Put(ctx, "a", nil, 1, ""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := prov.Get(nil, "a"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if err := prov.Delete(nil, "a"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := prov.Exists(nil, "a"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}

	// EnsureBucket creates missing bucket, then succeeds idempotently on existing bucket.
	if err := prov.EnsureBucket(ctx); err != nil {
		t.Fatalf("EnsureBucket create: %v", err)
	}
	if err := prov.EnsureBucket(ctx); err != nil {
		t.Fatalf("EnsureBucket existing: %v", err)
	}
	// EnsureBucket when HeadBucket fails and CreateBucket returns BucketAlreadyOwnedByYou.
	tr.forceStatus = http.StatusConflict
	tr.forceBody = `<Error><Code>BucketAlreadyOwnedByYou</Code><Message>owned</Message></Error>`
	if err := prov.EnsureBucket(ctx); err != nil {
		t.Fatalf("EnsureBucket already owned: %v", err)
	}
	// EnsureBucket real error.
	tr.forceStatus = http.StatusInternalServerError
	tr.forceBody = `<Error><Code>InternalError</Code><Message>boom</Message></Error>`
	if err := prov.EnsureBucket(ctx); err == nil {
		t.Fatal("expected EnsureBucket 500 error")
	}
	tr.forceStatus = 0

	// Put / Exists / Get / Delete lifecycle.
	if err := prov.Put(ctx, "/doc.txt", bytes.NewReader([]byte("hello")), 5, "text/plain"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if ok, err := prov.Exists(ctx, "doc.txt"); err != nil || !ok {
		t.Fatalf("Exists expected true: %v %v", ok, err)
	}
	rc, err := prov.Get(ctx, "doc.txt")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "hello" {
		t.Fatalf("got %q", got)
	}
	if err := prov.Delete(ctx, "doc.txt"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	// Deleting missing object treats 404 as idempotent nil.
	if err := prov.Delete(ctx, "doc.txt"); err != nil {
		t.Fatalf("Delete missing: %v", err)
	}
	if ok, err := prov.Exists(ctx, "doc.txt"); err != nil || ok {
		t.Fatalf("Exists after delete expected false: %v %v", ok, err)
	}
	if _, err := prov.Get(ctx, "doc.txt"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("Get missing expected ErrNotFound, got %v", err)
	}

	// Non-404 error paths on Get, Delete, Exists.
	tr.forceStatus = http.StatusInternalServerError
	tr.forceBody = `<Error><Code>InternalError</Code><Message>boom</Message></Error>`
	if _, err := prov.Get(ctx, "doc.txt"); err == nil || errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("expected non-NotFound error on Get, got %v", err)
	}
	if err := prov.Delete(ctx, "doc.txt"); err == nil {
		t.Fatal("expected error on Delete")
	}
	if _, err := prov.Exists(ctx, "doc.txt"); err == nil {
		t.Fatal("expected error on Exists")
	}
	tr.forceStatus = 0

	// Empty prefix objectKey path and strict segment validation.
	noPref, err := NewWithClient(prov.client, "my-bucket", "")
	if err != nil {
		t.Fatal(err)
	}
	if k, err := noPref.objectKey("/a/b"); err != nil || k != "a/b" {
		t.Fatalf("unexpected key: %q err=%v", k, err)
	}
	for _, bad := range []string{"", " ", "/", "//", "../secret", "a/../b", "a\\b", "a\x00b", "a//b", "a/./b", "a/"} {
		if _, err := prov.objectKey(bad); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("objectKey(%q) expected ErrInvalid, got %v", bad, err)
		}
		if err := prov.Put(ctx, bad, bytes.NewReader([]byte("x")), 1, ""); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("Put(%q) expected ErrInvalid, got %v", bad, err)
		}
		if _, err := prov.Get(ctx, bad); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("Get(%q) expected ErrInvalid, got %v", bad, err)
		}
		if err := prov.Delete(ctx, bad); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("Delete(%q) expected ErrInvalid, got %v", bad, err)
		}
		if _, err := prov.Exists(ctx, bad); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("Exists(%q) expected ErrInvalid, got %v", bad, err)
		}
	}
	if _, err := NewWithClient(prov.client, "my-bucket", "../bad"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("bad prefix expected ErrInvalid, got %v", err)
	}
	if _, err := New(Config{Endpoint: "http://s3.local.test", Bucket: "b", KeyPrefix: "a\\b"}); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("backslash prefix expected ErrInvalid, got %v", err)
	}

	// EnsureBucket sends LocationConstraint when region != "us-east-1", and omits it for "us-east-1".
	trRegion := newFakeS3Transport()
	apProv, err := New(Config{
		Endpoint:        "http://s3.local.test",
		Region:          "ap-northeast-1",
		Bucket:          "tokyo-bucket",
		AccessKeyID:     "ak",
		SecretAccessKey: "sk",
		UsePathStyle:    true,
		HTTPClient:      &http.Client{Transport: trRegion},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := apProv.EnsureBucket(ctx); err != nil {
		t.Fatalf("ap-northeast-1 EnsureBucket: %v", err)
	}
	if !strings.Contains(trRegion.lastCreateBucket, "<LocationConstraint>ap-northeast-1</LocationConstraint>") {
		t.Fatalf("expected LocationConstraint in CreateBucket body, got %q", trRegion.lastCreateBucket)
	}
	trUS := newFakeS3Transport()
	usProv, err := New(Config{
		Endpoint:        "http://s3.local.test",
		Region:          "us-east-1",
		Bucket:          "us-bucket",
		AccessKeyID:     "ak",
		SecretAccessKey: "sk",
		UsePathStyle:    true,
		HTTPClient:      &http.Client{Transport: trUS},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := usProv.EnsureBucket(ctx); err != nil {
		t.Fatalf("us-east-1 EnsureBucket: %v", err)
	}
	if strings.Contains(trUS.lastCreateBucket, "LocationConstraint") {
		t.Fatalf("us-east-1 must NOT send LocationConstraint, got %q", trUS.lastCreateBucket)
	}

	// isNotFound branch coverage.
	if !isNotFound(&types.NoSuchKey{}) || !isNotFound(&types.NotFound{}) {
		t.Fatal("expected NoSuchKey/NotFound true")
	}
	if !isNotFound(staticAPIError{code: "404"}) || isNotFound(staticAPIError{code: "AccessDenied"}) {
		t.Fatal("unexpected staticAPIError result")
	}
	if isNotFound(errors.New("other")) {
		t.Fatal("expected false for generic error")
	}
}
