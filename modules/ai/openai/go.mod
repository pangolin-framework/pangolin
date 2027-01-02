module github.com/pangolin-framework/pangolin/modules/ai/openai

go 1.27.0

toolchain go1.27.5

retract v0.9.0 // Retracted due to invalid character in design document filenames breaking module zip creation; superseded by v0.9.1.

replace github.com/pangolin-framework/pangolin => ../../..

require (
	github.com/openai/openai-go/v4 v4.17.0
	github.com/pangolin-framework/pangolin v0.11.1
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/coder/websocket v1.8.17 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.14.1 // indirect
	github.com/tidwall/gjson v1.21.2 // indirect
	github.com/tidwall/match v1.2.0 // indirect
	github.com/tidwall/pretty v1.3.1 // indirect
	github.com/tidwall/sjson v1.2.12 // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)
