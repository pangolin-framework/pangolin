module github.com/pangolin-framework/pangolin/platform/cache/redis

go 1.27.0

toolchain go1.27.4

retract v0.7.0 // Retracted due to tag republish checksum mismatch; superseded by v0.7.1.
retract v0.9.0 // Retracted due to invalid character in design document filenames breaking module zip creation; superseded by v0.9.1.

require (
	github.com/pangolin-framework/pangolin v0.10.0
	github.com/redis/go-redis/v9 v9.11.0
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/dgryski/go-rendezvous v0.0.0-20200823014737-9f7001d12a5f // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.12.0 // indirect
	go.opentelemetry.io/otel v1.47.0 // indirect
	go.opentelemetry.io/otel/metric v1.47.0 // indirect
	go.opentelemetry.io/otel/trace v1.47.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace github.com/pangolin-framework/pangolin => ../../..
