module github.com/pangolin-framework/pangolin/platform/blob/s3

go 1.27.0

toolchain go1.27.5

retract v0.7.0 // Retracted due to tag republish checksum mismatch; superseded by v0.7.1.

retract v0.9.0 // Retracted due to invalid character in design document filenames breaking module zip creation; superseded by v0.9.1.

require (
	github.com/aws/aws-sdk-go-v2 v1.51.5
	github.com/aws/aws-sdk-go-v2/credentials v1.22.6
	github.com/aws/aws-sdk-go-v2/service/s3 v1.119.6
	github.com/aws/smithy-go v1.34.0
	github.com/pangolin-framework/pangolin v0.11.1
)

require (
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.8.4 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.23 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.23 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.23 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.34 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/checksum v1.11.24 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.23 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/s3shared v1.21.5 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.14.1 // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace github.com/pangolin-framework/pangolin => ../../..
