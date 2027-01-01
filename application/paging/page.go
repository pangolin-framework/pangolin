package paging

import "fmt"

// BuildPage converts a Limit+1 fetch result into a canonical PageResult.
// Items is always non-nil so JSON encoding produces [] rather than null.
// When HasMore is true and nextCursor is non-nil, nextCursor is invoked with
// the last returned item to populate NextCursor.
func BuildPage[T any](fetched []T, total int64, n NormalizedRequest, nextCursor func(T) (string, error)) (PageResult[T], error) {
	if n.Limit <= 0 {
		return PageResult[T]{}, fmt.Errorf("%w: %w: normalized limit must be positive", ErrInvalid, ErrLimitOutOfRange)
	}
	if n.Offset < 0 {
		return PageResult[T]{}, fmt.Errorf("%w: %w: normalized offset must be non-negative", ErrInvalid, ErrOffsetOutOfRange)
	}
	hasMore := len(fetched) > n.Limit
	count := min(len(fetched), n.Limit)
	items := make([]T, count)
	copy(items, fetched[:count])
	page := PageResult[T]{
		Items:   items,
		Total:   total,
		Limit:   n.Limit,
		Offset:  n.Offset,
		HasMore: hasMore,
	}
	if hasMore && nextCursor != nil {
		cursor, err := nextCursor(items[len(items)-1])
		if err != nil {
			return PageResult[T]{}, err
		}
		page.NextCursor = cursor
	}
	return page, nil
}

// SlicePage applies canonical pagination semantics to an already-sorted
// in-memory slice (intended for MemoryStores and test doubles). Total is the
// full count before applying cursor or offset. When n.UsingCursor() is true,
// after must be non-nil and returns true strictly for rows after the cursor.
func SlicePage[T any](all []T, n NormalizedRequest, after func(T) bool, nextCursor func(T) (string, error)) (PageResult[T], error) {
	total := int64(len(all))
	var candidate []T
	switch {
	case n.UsingCursor():
		if after == nil {
			return PageResult[T]{}, fmt.Errorf("%w: %w: cursor predicate required", ErrInvalid, ErrCursorInvalid)
		}
		candidate = make([]T, 0, min(len(all), n.FetchLimit()))
		for _, item := range all {
			if !after(item) {
				continue
			}
			candidate = append(candidate, item)
			if len(candidate) >= n.FetchLimit() {
				break
			}
		}
	case n.Offset > 0:
		if n.Offset < len(all) {
			end := n.Offset + min(len(all)-n.Offset, n.FetchLimit())
			candidate = all[n.Offset:end]
		}
	default:
		end := min(len(all), n.FetchLimit())
		candidate = all[:end]
	}
	return BuildPage(candidate, total, n, nextCursor)
}

// MapSlice explicitly transforms each element of in without reflection.
// It always returns a non-nil slice.
func MapSlice[In, Out any](in []In, fn func(In) Out) []Out {
	out := make([]Out, len(in))
	for i, item := range in {
		out[i] = fn(item)
	}
	return out
}

// MapSliceErr explicitly transforms each element of in without reflection,
// stopping on the first error.
func MapSliceErr[In, Out any](in []In, fn func(In) (Out, error)) ([]Out, error) {
	out := make([]Out, len(in))
	for i, item := range in {
		mapped, err := fn(item)
		if err != nil {
			return nil, err
		}
		out[i] = mapped
	}
	return out, nil
}

// MapPage converts a PageResult[In] into PageResult[Out] using an explicit
// zero-reflection projection function.
func MapPage[In, Out any](p PageResult[In], fn func(In) Out) PageResult[Out] {
	return PageResult[Out]{
		Items:      MapSlice(p.Items, fn),
		Total:      p.Total,
		Limit:      p.Limit,
		Offset:     p.Offset,
		NextCursor: p.NextCursor,
		HasMore:    p.HasMore,
	}
}

// MapPageErr converts a PageResult[In] into PageResult[Out] using an explicit
// fallible projection function without reflection.
func MapPageErr[In, Out any](p PageResult[In], fn func(In) (Out, error)) (PageResult[Out], error) {
	items, err := MapSliceErr(p.Items, fn)
	if err != nil {
		return PageResult[Out]{}, err
	}
	return PageResult[Out]{
		Items:      items,
		Total:      p.Total,
		Limit:      p.Limit,
		Offset:     p.Offset,
		NextCursor: p.NextCursor,
		HasMore:    p.HasMore,
	}, nil
}
