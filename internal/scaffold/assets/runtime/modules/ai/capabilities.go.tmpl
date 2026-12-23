package ai

import "context"

// Generator performs a single non-streaming model generation.
type Generator interface {
	Generate(ctx context.Context, req GenerateRequest) (GenerateResponse, error)
}

// Streamer performs incremental streaming model generation.
type Streamer interface {
	Stream(ctx context.Context, req GenerateRequest, emit func(StreamEvent) error) (GenerateResponse, error)
}

// StructuredGenerator performs strict JSON-Schema constrained generation.
type StructuredGenerator interface {
	GenerateStructured(ctx context.Context, req GenerateRequest) (GenerateResponse, error)
}

// Compactor is an optional capability for provider-side context compaction.
type Compactor interface {
	Compact(ctx context.Context, req CompactRequest) (CompactResponse, error)
}
