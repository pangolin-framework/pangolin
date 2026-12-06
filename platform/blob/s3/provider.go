// Package s3 implements platform/blob.Provider for AWS S3 and S3-compatible
// object stores (MinIO, Cloudflare R2, Garage, Ceph RGW) via aws-sdk-go-v2.
package s3

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/pangolin-framework/pangolin/platform/blob"
)

// Config configures an S3-compatible blob Provider.
type Config struct {
	Endpoint        string // Optional custom endpoint (e.g. http://127.0.0.1:29000 for MinIO).
	Region          string // Defaults to "us-east-1" when empty.
	Bucket          string // Required bucket name.
	KeyPrefix       string // Optional object key prefix inside the bucket.
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	UsePathStyle    bool // Enable for MinIO / LocalStack / path-style endpoints.
	HTTPClient      *http.Client
}

// Provider implements platform/blob.Provider over aws-sdk-go-v2/service/s3.
type Provider struct {
	client    *awss3.Client
	bucket    string
	keyPrefix string
	region    string
}

// New constructs an S3 Provider from Config.
func New(cfg Config) (*Provider, error) {
	if strings.TrimSpace(cfg.Bucket) == "" {
		return nil, blob.ErrInvalid
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "us-east-1"
	}
	awsCfg := aws.Config{
		Region: region,
	}
	if cfg.AccessKeyID != "" || cfg.SecretAccessKey != "" {
		awsCfg.Credentials = credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, cfg.SessionToken)
	}
	if cfg.HTTPClient != nil {
		awsCfg.HTTPClient = cfg.HTTPClient
	}
	client := awss3.NewFromConfig(awsCfg, func(o *awss3.Options) {
		o.UsePathStyle = cfg.UsePathStyle
		if strings.TrimSpace(cfg.Endpoint) != "" {
			o.BaseEndpoint = aws.String(strings.TrimSpace(cfg.Endpoint))
		}
	})
	p, err := NewWithClient(client, cfg.Bucket, cfg.KeyPrefix)
	if err != nil {
		return nil, err
	}
	p.region = region
	return p, nil
}

// NewWithClient wraps an already configured *awss3.Client.
func NewWithClient(client *awss3.Client, bucket, keyPrefix string) (*Provider, error) {
	if client == nil || strings.TrimSpace(bucket) == "" {
		return nil, blob.ErrInvalid
	}
	if strings.ContainsRune(keyPrefix, 0) || strings.Contains(keyPrefix, "\\") {
		return nil, blob.ErrInvalid
	}
	trimmedPrefix := strings.Trim(strings.TrimSpace(keyPrefix), "/")
	if trimmedPrefix != "" {
		for _, seg := range strings.Split(trimmedPrefix, "/") {
			if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "..") {
				return nil, blob.ErrInvalid
			}
		}
	}
	return &Provider{
		client:    client,
		bucket:    strings.TrimSpace(bucket),
		keyPrefix: trimmedPrefix,
		region:    strings.TrimSpace(client.Options().Region),
	}, nil
}

// EnsureBucket creates the configured bucket if it does not already exist.
func (p *Provider) EnsureBucket(ctx context.Context) error {
	if ctx == nil {
		return blob.ErrInvalid
	}
	_, err := p.client.HeadBucket(ctx, &awss3.HeadBucketInput{Bucket: aws.String(p.bucket)})
	if err == nil {
		return nil
	}
	in := &awss3.CreateBucketInput{Bucket: aws.String(p.bucket)}
	if r := strings.TrimSpace(p.region); r != "" && r != "us-east-1" {
		in.CreateBucketConfiguration = &types.CreateBucketConfiguration{
			LocationConstraint: types.BucketLocationConstraint(r),
		}
	}
	_, err = p.client.CreateBucket(ctx, in)
	if err != nil {
		var owned *types.BucketAlreadyOwnedByYou
		var exists *types.BucketAlreadyExists
		if errors.As(err, &owned) || errors.As(err, &exists) {
			return nil
		}
		return err
	}
	return nil
}

func (p *Provider) objectKey(storageKey string) (string, error) {
	if strings.TrimSpace(storageKey) == "" ||
		strings.ContainsRune(storageKey, 0) ||
		strings.Contains(storageKey, "\\") {
		return "", blob.ErrInvalid
	}
	k := strings.TrimPrefix(storageKey, "/")
	if k == "" {
		return "", blob.ErrInvalid
	}
	for _, seg := range strings.Split(k, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "..") {
			return "", blob.ErrInvalid
		}
	}
	if p.keyPrefix == "" {
		return k, nil
	}
	return p.keyPrefix + "/" + k, nil
}

func (p *Provider) Put(ctx context.Context, storageKey string, r io.Reader, size int64, contentType string) error {
	if ctx == nil || r == nil {
		return blob.ErrInvalid
	}
	key, err := p.objectKey(storageKey)
	if err != nil {
		return err
	}
	in := &awss3.PutObjectInput{
		Bucket: aws.String(p.bucket),
		Key:    aws.String(key),
		Body:   r,
	}
	if size >= 0 {
		in.ContentLength = aws.Int64(size)
	}
	if strings.TrimSpace(contentType) != "" {
		in.ContentType = aws.String(contentType)
	}
	_, err = p.client.PutObject(ctx, in)
	return err
}

func (p *Provider) Get(ctx context.Context, storageKey string) (io.ReadCloser, error) {
	if ctx == nil {
		return nil, blob.ErrInvalid
	}
	key, err := p.objectKey(storageKey)
	if err != nil {
		return nil, err
	}
	out, err := p.client.GetObject(ctx, &awss3.GetObjectInput{
		Bucket: aws.String(p.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		if isNotFound(err) {
			return nil, blob.ErrNotFound
		}
		return nil, err
	}
	return out.Body, nil
}

func (p *Provider) Delete(ctx context.Context, storageKey string) error {
	if ctx == nil {
		return blob.ErrInvalid
	}
	key, err := p.objectKey(storageKey)
	if err != nil {
		return err
	}
	_, err = p.client.DeleteObject(ctx, &awss3.DeleteObjectInput{
		Bucket: aws.String(p.bucket),
		Key:    aws.String(key),
	})
	if err != nil && !isNotFound(err) {
		return err
	}
	return nil
}

func (p *Provider) Exists(ctx context.Context, storageKey string) (bool, error) {
	if ctx == nil {
		return false, blob.ErrInvalid
	}
	key, err := p.objectKey(storageKey)
	if err != nil {
		return false, err
	}
	_, err = p.client.HeadObject(ctx, &awss3.HeadObjectInput{
		Bucket: aws.String(p.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		if isNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func isNotFound(err error) bool {
	var noKey *types.NoSuchKey
	var notFound *types.NotFound
	if errors.As(err, &noKey) || errors.As(err, &notFound) {
		return true
	}
	var respErr *smithyhttp.ResponseError
	if errors.As(err, &respErr) && respErr.HTTPStatusCode() == http.StatusNotFound {
		return true
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := apiErr.ErrorCode()
		return code == "NoSuchKey" || code == "NotFound" || code == "404"
	}
	return false
}

var _ blob.Provider = (*Provider)(nil)
