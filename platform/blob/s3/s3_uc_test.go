package s3_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/platform/blob/s3"
)

func requireS3Config(t *testing.T) s3.Config {
	t.Helper()
	ep := os.Getenv("PANGOLIN_S3_ENDPOINT")
	bucket := os.Getenv("PANGOLIN_S3_BUCKET")
	if ep == "" || bucket == "" {
		t.Skip("UC-ENV: PANGOLIN_S3_ENDPOINT or PANGOLIN_S3_BUCKET not set; skipping external S3 contract test")
	}
	return s3.Config{
		Endpoint:        ep,
		Region:          os.Getenv("PANGOLIN_S3_REGION"),
		Bucket:          bucket,
		KeyPrefix:       fmt.Sprintf("uc-test-%d", time.Now().UnixNano()),
		AccessKeyID:     os.Getenv("PANGOLIN_S3_ACCESS_KEY"),
		SecretAccessKey: os.Getenv("PANGOLIN_S3_SECRET_KEY"),
		UsePathStyle:    true,
	}
}

func TestUC_BLB_08_S3ProviderContractParity(t *testing.T) {
	cfg := requireS3Config(t)
	prov, err := s3.New(cfg)
	if err != nil {
		t.Fatalf("s3.New: %v", err)
	}
	ctx := context.Background()

	t.Run("happy-put-get-and-delete-roundtrip", func(t *testing.T) {
		key := "t-alpha/hello.txt"
		body := []byte("s3-contract-payload")
		if err := prov.Put(ctx, key, bytes.NewReader(body), int64(len(body)), "text/plain"); err != nil {
			t.Fatalf("Put: %v", err)
		}
		rc, err := prov.Get(ctx, key)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		got, _ := io.ReadAll(rc)
		_ = rc.Close()
		if !bytes.Equal(got, body) {
			t.Fatalf("Get body = %q, want %q", string(got), string(body))
		}
		if err := prov.Delete(ctx, key); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, err := prov.Get(ctx, key); err == nil {
			t.Fatal("expected Get after Delete to fail")
		}
	})

	t.Run("negative-traversal-or-empty-key-rejected", func(t *testing.T) {
		for _, bad := range []string{"../escape", "//abs", "a\\b", ""} {
			if err := prov.Put(ctx, bad, strings.NewReader("x"), 1, "text/plain"); err == nil {
				t.Fatalf("Put(%q) unexpectedly succeeded", bad)
			}
		}
	})

	t.Run("boundary-missing-bucket-config-rejected", func(t *testing.T) {
		if _, err := s3.New(s3.Config{Endpoint: cfg.Endpoint}); err == nil {
			t.Fatal("expected empty Bucket config to fail")
		}
	})
}
