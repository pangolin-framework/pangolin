package paging

import (
	"math"
	"testing"
)

func TestSlicePageMaxLimitWithOffset(t *testing.T) {
	n, err := (Config{MaxLimit: math.MaxInt}).Normalize(PageRequest{Offset: 1, Limit: math.MaxInt})
	if err != nil {
		t.Fatal(err)
	}
	p, err := SlicePage([]int{1, 2}, n, nil, nil)
	if err != nil || len(p.Items) != 1 || p.Items[0] != 2 || p.HasMore {
		t.Fatalf("page=%+v err=%v", p, err)
	}
}
