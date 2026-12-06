package serialnumber

import (
	"testing"
	"time"
)

func BenchmarkCompileAndRender(b *testing.B) {
	def := Definition{
		Name: "bench_order",
		Segments: []Segment{
			LiteralSegment("ORD-"),
			DateSegment("yyyyMM"),
			LiteralSegment("-"),
			DiskSegment(DiskDigit),
			DiskSegment(DiskDigit),
			DiskSegment(DiskDigit),
			DiskSegment(DiskDigit),
		},
		OverflowTiers: []OverflowTier{
			{Disks: []DiskSpec{
				{Kind: DiskAlpha},
				{Kind: DiskDigit},
				{Kind: DiskDigit},
				{Kind: DiskDigit},
			}},
		},
	}
	ct, rep := Compile(def, nil)
	if !rep.Valid {
		b.Fatalf("compile failed: %+v", rep)
	}
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := ct.Render(int64(i%10000), now, nil); err != nil {
			b.Fatal(err)
		}
	}
}
