// Command fixture provisions only a loopback disposable UC bucket.
package main

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func run() error {
	endpoint, err := url.Parse(os.Getenv("PANGOLIN_S3_ENDPOINT"))
	if err != nil {
		return err
	}
	ip := net.ParseIP(endpoint.Hostname())
	bucket := os.Getenv("PANGOLIN_S3_BUCKET")
	local := ip != nil && ip.IsLoopback() || endpoint.Hostname() == "s3" && os.Getenv("PANGOLIN_UC_DISPOSABLE_SERVICES") == "1"
	if !local || !strings.HasPrefix(bucket, "pangolin-uc-") {
		return fmt.Errorf("fixture requires a loopback endpoint and pangolin-uc- bucket")
	}
	region := os.Getenv("PANGOLIN_S3_REGION")
	if region == "" {
		region = "us-east-1"
	}
	client := s3.NewFromConfig(aws.Config{Region: region, Credentials: credentials.NewStaticCredentialsProvider(os.Getenv("PANGOLIN_S3_ACCESS_KEY"), os.Getenv("PANGOLIN_S3_SECRET_KEY"), "")}, func(options *s3.Options) {
		options.UsePathStyle = true
		options.BaseEndpoint = aws.String(endpoint.String())
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)}); err == nil {
		return nil
	}
	_, err = client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	return err
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
