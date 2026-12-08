package s3

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/platform/blob"
)

func TestValidation(t *testing.T) {
	if _, err := New(Config{}); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty bucket, got %v", err)
	}
	if _, err := NewWithClient(nil, "b", ""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil client, got %v", err)
	}
}

// TestLiveS3Provider runs against real MinIO started via deploy/compose/v04-infra.yaml
// when PANGOLIN_S3_ENDPOINT is set (e.g. http://127.0.0.1:29000).
func TestLiveS3Provider(t *testing.T) {
	endpoint := os.Getenv("PANGOLIN_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("PANGOLIN_S3_ENDPOINT not set; run against real MinIO via deploy/compose/v04-infra.yaml")
	}
	accessKey := os.Getenv("PANGOLIN_S3_ACCESS_KEY")
	if accessKey == "" {
		accessKey = "pangolin"
	}
	secretKey := os.Getenv("PANGOLIN_S3_SECRET_KEY")
	if secretKey == "" {
		secretKey = "pangolin-local-secret"
	}
	prov, err := New(Config{
		Endpoint:        endpoint,
		Region:          "us-east-1",
		Bucket:          "pangolin-v04-test",
		KeyPrefix:       "live",
		AccessKeyID:     accessKey,
		SecretAccessKey: secretKey,
		UsePathStyle:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := prov.EnsureBucket(ctx); err != nil {
		t.Fatalf("EnsureBucket failed: %v", err)
	}

	key := "tenant-a/invoices/obj-" + time.Now().Format("150405.000000")
	payload := []byte("hello real S3 MinIO from panGOlin v0.7.0")
	if err := prov.Put(ctx, key, bytes.NewReader(payload), int64(len(payload)), "text/plain"); err != nil {
		t.Fatalf("Put failed: %v", err)
	}
	exists, err := prov.Exists(ctx, key)
	if err != nil || !exists {
		t.Fatalf("Exists expected true, got %v err=%v", exists, err)
	}
	rc, err := prov.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: got %q", got)
	}
	if err := prov.Delete(ctx, key); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	exists, err = prov.Exists(ctx, key)
	if err != nil || exists {
		t.Fatalf("Exists after delete expected false, got %v err=%v", exists, err)
	}
	if _, err := prov.Get(ctx, key); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("Get after delete expected ErrNotFound, got %v", err)
	}
}
