package objectversioning

// UpdatePair pairs an existing current entity with its desired snapshot entity.
type UpdatePair[T any] struct {
	Current  T
	Snapshot T
}

// ReconcilePlan categorizes child collection reconciliation actions required
// to restore a live collection to a historical snapshot cleanly, including
// reviving soft-deleted rows instead of re-inserting duplicate keys.
type ReconcilePlan[T any] struct {
	Add               []T
	Update            []UpdatePair[T]
	Remove            []T
	ReviveSoftDeleted []UpdatePair[T]
}

// Reconcile computes Add, Update, Remove, and ReviveSoftDeleted diffs between
// current entities (including soft-deleted rows if loaded) and snapshot entities
// aligned by keyFn.
func Reconcile[T any, K comparable](
	current []T,
	snapshot []T,
	keyFn func(T) K,
	isSoftDeleted func(T) bool,
	equalFn func(a, b T) bool,
) ReconcilePlan[T] {
	curMap := make(map[K]T, len(current))
	for _, item := range current {
		k := keyFn(item)
		if existing, exists := curMap[k]; exists && isSoftDeleted != nil {
			if !isSoftDeleted(existing) && isSoftDeleted(item) {
				continue
			}
		}
		curMap[k] = item
	}
	snapKeys := make(map[K]struct{}, len(snapshot))
	var plan ReconcilePlan[T]

	for _, desired := range snapshot {
		k := keyFn(desired)
		if _, dup := snapKeys[k]; dup {
			continue
		}
		snapKeys[k] = struct{}{}
		existing, found := curMap[k]
		if !found {
			plan.Add = append(plan.Add, desired)
			continue
		}
		if isSoftDeleted != nil && isSoftDeleted(existing) {
			plan.ReviveSoftDeleted = append(plan.ReviveSoftDeleted, UpdatePair[T]{Current: existing, Snapshot: desired})
			continue
		}
		if equalFn == nil || !equalFn(existing, desired) {
			plan.Update = append(plan.Update, UpdatePair[T]{Current: existing, Snapshot: desired})
		}
	}

	for _, existing := range current {
		if isSoftDeleted != nil && isSoftDeleted(existing) {
			continue
		}
		if _, wanted := snapKeys[keyFn(existing)]; !wanted {
			plan.Remove = append(plan.Remove, existing)
		}
	}
	return plan
}
