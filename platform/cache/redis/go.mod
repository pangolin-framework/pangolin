module github.com/pangolin-framework/pangolin/platform/cache/redis

go 1.27.0

toolchain go1.27.5

retract v0.7.0 // Retracted due to tag republish checksum mismatch; superseded by v0.7.1.

retract v0.9.0 // Retracted due to invalid character in design document filenames breaking module zip creation; superseded by v0.9.1.

require (
	github.com/pangolin-framework/pangolin v0.11.1
	github.com/redis/go-redis/v9 v9.24.1
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.14.1 // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace github.com/pangolin-framework/pangolin => ../../..
