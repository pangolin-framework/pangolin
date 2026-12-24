package di

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/uid"
)

const uidGeneratorTokenName = "github.com/pangolin-framework/pangolin/kernel/uid.Generator"

// UIDGeneratorKey is the canonical DI token for uid.Generator, matching
// module.Contract[uid.Generator]().
var UIDGeneratorKey = NewKey[uid.Generator](uidGeneratorTokenName)

// UIDGeneratorProvider builds the canonical Singleton Provider for
// uid.Generator. When gen is nil (or typed-nil), the factory resolves ClockKey
// from the container (falling back to clock.Effective(clk)) and builds
// uid.NewV7(resolvedClk).
func UIDGeneratorProvider(gen uid.Generator, clk clock.Clock) Provider {
	fallbackClk := clock.Effective(clk)
	var deps []Token
	if uid.IsNilGenerator(gen) && clk == nil {
		deps = []Token{ClockKey}
	}
	return Provider{
		Key:       UIDGeneratorKey,
		Lifetime:  Singleton,
		DependsOn: deps,
		Factory: func(ctx context.Context, resolver Resolver) (any, Cleanup, error) {
			if !uid.IsNilGenerator(gen) {
				return gen, nil, nil
			}
			resolved := fallbackClk
			if clk == nil && !isNilInterface(resolver) {
				if c, err := ResolveClock(ctx, resolver); err == nil && c != nil {
					resolved = c
				}
			}
			return uid.NewV7(resolved), nil, nil
		},
	}
}

// ProvideUIDGenerator registers UIDGeneratorKey as a Singleton on b.
func ProvideUIDGenerator(b Builder, gen uid.Generator, clk clock.Clock) error {
	if isNilInterface(b) {
		return fmt.Errorf("di ProvideUIDGenerator: builder is nil")
	}
	return b.Provide(UIDGeneratorProvider(gen, clk))
}

// ReplaceUIDGenerator replaces UIDGeneratorKey on b with an audited reason.
func ReplaceUIDGenerator(b Builder, gen uid.Generator, clk clock.Clock, reason string) error {
	if isNilInterface(b) {
		return fmt.Errorf("di ReplaceUIDGenerator: builder is nil")
	}
	return b.Replace(UIDGeneratorProvider(gen, clk), reason)
}

// ResolveUIDGenerator resolves uid.Generator from resolver using UIDGeneratorKey.
func ResolveUIDGenerator(ctx context.Context, resolver Resolver) (uid.Generator, error) {
	return ResolveKey(ctx, resolver, UIDGeneratorKey)
}
