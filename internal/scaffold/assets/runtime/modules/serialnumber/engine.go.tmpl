package serialnumber

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	validDispenserName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	digitSymbols       = []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}
	alphaSymbols       = []string{
		"A", "B", "C", "D", "E", "F", "G", "H", "I", "J", "K", "L", "M",
		"N", "O", "P", "Q", "R", "S", "T", "U", "V", "W", "X", "Y", "Z",
	}
)

type compiledDisk struct {
	kind    DiskKind
	symbols []string
}

type compiledTier struct {
	disks    []compiledDisk
	capacity int64
}

// CompiledTemplate is a validated, immutable odometer engine for one Definition.
type CompiledTemplate struct {
	Def               Definition
	tiers             []compiledTier // index 0 is Tier 0 (primary disks)
	diskSegIndices    []int          // indices in Def.Segments where Type == SegmentDisk
	keyFields         []string       // sorted unique InKey field sources
	fieldSources      []string       // all referenced field sources
	startOffset       int64
	tier0Remaining    int64
	capacity          int64 // raw Tier 0 capacity
	effectiveCapacity int64 // (C0 - startOffset) + sum(C1..Cm)
	structureHash     string
	thresholds        []int // sorted unique 1..100
}

func resolveDiskSymbols(kind DiskKind, custom []string) ([]string, error) {
	switch kind {
	case DiskDigit:
		return digitSymbols, nil
	case DiskAlpha:
		return alphaSymbols, nil
	case DiskCustom:
		if len(custom) < 2 {
			return nil, fmt.Errorf("custom disk requires at least 2 symbols")
		}
		seen := make(map[string]struct{}, len(custom))
		out := make([]string, len(custom))
		for i, s := range custom {
			if s == "" {
				return nil, fmt.Errorf("custom disk symbol at index %d must be non-empty", i)
			}
			if _, dup := seen[s]; dup {
				return nil, fmt.Errorf("custom disk has duplicate symbol %q", s)
			}
			seen[s] = struct{}{}
			out[i] = s
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported disk kind %q", kind)
	}
}

func computeTierCapacity(disks []compiledDisk) (int64, error) {
	if len(disks) == 0 {
		return 0, fmt.Errorf("tier must contain at least one disk")
	}
	var capAcc int64 = 1
	for _, d := range disks {
		radix := int64(len(d.symbols))
		if capAcc > math.MaxInt64/radix {
			return 0, fmt.Errorf("disk capacity overflows int64")
		}
		capAcc *= radix
	}
	return capAcc, nil
}

type dateUnits struct {
	year, month, day bool
}

func parseDateFormat(format string) (dateUnits, error) {
	if format == "" {
		return dateUnits{}, fmt.Errorf("empty date format")
	}
	var u dateUnits
	for i := 0; i < len(format); {
		switch {
		case strings.HasPrefix(format[i:], "yyyy"):
			u.year = true
			i += 4
		case strings.HasPrefix(format[i:], "yy"):
			u.year = true
			i += 2
		case strings.HasPrefix(format[i:], "MM"):
			u.month = true
			i += 2
		case strings.HasPrefix(format[i:], "dd"):
			u.day = true
			i += 2
		case format[i] == '-' || format[i] == '/' || format[i] == '.':
			i++
		default:
			return dateUnits{}, fmt.Errorf("unsupported date format token near %q in %q", format[i:], format)
		}
	}
	if !u.year && !u.month && !u.day {
		return dateUnits{}, fmt.Errorf("date format %q contains no date tokens", format)
	}
	return u, nil
}

func formatDateSegment(t time.Time, format string) string {
	var sb strings.Builder
	for i := 0; i < len(format); {
		switch {
		case strings.HasPrefix(format[i:], "yyyy"):
			sb.WriteString(t.Format("2006"))
			i += 4
		case strings.HasPrefix(format[i:], "yy"):
			sb.WriteString(t.Format("06"))
			i += 2
		case strings.HasPrefix(format[i:], "MM"):
			sb.WriteString(t.Format("01"))
			i += 2
		case strings.HasPrefix(format[i:], "dd"):
			sb.WriteString(t.Format("02"))
			i += 2
		default:
			sb.WriteByte(format[i])
			i++
		}
	}
	return sb.String()
}

func tierLengthRange(t compiledTier) (minLen, maxLen int, uniformPerSlot bool) {
	uniformPerSlot = true
	for _, d := range t.disks {
		dMin, dMax := math.MaxInt, 0
		for _, sym := range d.symbols {
			l := utf8.RuneCountInString(sym)
			if l < dMin {
				dMin = l
			}
			if l > dMax {
				dMax = l
			}
		}
		if dMin != dMax {
			uniformPerSlot = false
		}
		minLen += dMin
		maxLen += dMax
	}
	return minLen, maxLen, uniformPerSlot
}

func slotLength(d compiledDisk) int {
	return utf8.RuneCountInString(d.symbols[0])
}

func symbolSetsDisjoint(a, b []string) bool {
	set := make(map[string]struct{}, len(a))
	for _, s := range a {
		set[s] = struct{}{}
	}
	for _, s := range b {
		if _, exists := set[s]; exists {
			return false
		}
	}
	return true
}

// provePairwiseDisjoint proves in O(m * |Sigma|) that two tiers can never
// produce the same rendered disk string.
func provePairwiseDisjoint(a, b compiledTier) (bool, string) {
	aMin, aMax, aUniform := tierLengthRange(a)
	bMin, bMax, bUniform := tierLengthRange(b)
	// Disjoint total rendered lengths => impossible to collide.
	if aMax < bMin || bMax < aMin {
		return true, ""
	}
	// Same number of disks and matching per-slot fixed widths => check if any
	// position i has completely disjoint symbol sets (A_i ∩ B_i = ∅).
	if aUniform && bUniform && len(a.disks) == len(b.disks) {
		sameSlotWidths := true
		for i := range a.disks {
			if slotLength(a.disks[i]) != slotLength(b.disks[i]) {
				sameSlotWidths = false
				break
			}
		}
		if sameSlotWidths {
			for i := range a.disks {
				if symbolSetsDisjoint(a.disks[i].symbols, b.disks[i].symbols) {
					return true, ""
				}
			}
			return false, "OVERFLOW_TIER_OVERLAP"
		}
	}
	return false, "OVERFLOW_TIER_UNPROVABLE"
}

func parseStartOffset(start string, disks []compiledDisk) (int64, error) {
	if start == "" {
		return 0, nil
	}
	// Match symbols left-to-right across disks.
	pos := 0
	var offset int64
	for i, d := range disks {
		matchedIdx := -1
		matchedLen := 0
		for idx, sym := range d.symbols {
			if strings.HasPrefix(start[pos:], sym) && len(sym) > matchedLen {
				matchedIdx = idx
				matchedLen = len(sym)
			}
		}
		if matchedIdx < 0 {
			return 0, fmt.Errorf("start %q does not match disk %d alphabet", start, i)
		}
		offset = offset*int64(len(d.symbols)) + int64(matchedIdx)
		pos += matchedLen
	}
	if pos != len(start) {
		return 0, fmt.Errorf("start %q has trailing unconsumed characters %q", start, start[pos:])
	}
	return offset, nil
}

// Compile validates def statically and returns a CompiledTemplate alongside a
// detailed ValidationReport (including start and tier-boundary preview samples).
func Compile(def Definition, sources *ValueSourceRegistry) (*CompiledTemplate, ValidationReport) {
	rep := ValidationReport{Valid: true}
	addErr := func(field, code, msg string) {
		rep.Valid = false
		rep.Errors = append(rep.Errors, ValidationError{Field: field, Code: code, Message: msg})
	}

	def.Name = strings.TrimSpace(def.Name)
	if !validDispenserName.MatchString(def.Name) {
		addErr("name", "INVALID_NAME", "dispenser name must match ^[A-Za-z0-9_-]{1,64}$")
	}
	if def.OverflowPolicy == "" {
		def.OverflowPolicy = OverflowReject
	} else if def.OverflowPolicy != OverflowReject && def.OverflowPolicy != OverflowWrap {
		addErr("overflowPolicy", "INVALID_OVERFLOW_POLICY", "overflowPolicy must be reject or wrap")
	}
	if len(def.Segments) == 0 {
		addErr("segments", "EMPTY_SEGMENTS", "at least one segment is required")
	}

	var tier0Disks []compiledDisk
	var diskIndices []int
	var units dateUnits
	keyFieldSet := map[string]struct{}{}
	fieldSourceSet := map[string]struct{}{}

	for i, seg := range def.Segments {
		fieldPath := fmt.Sprintf("segments[%d]", i)
		switch seg.Type {
		case SegmentLiteral:
			if seg.Value == "" {
				addErr(fieldPath, "EMPTY_LITERAL", "literal segment value must be non-empty")
			}
		case SegmentDate:
			u, err := parseDateFormat(seg.Format)
			if err != nil {
				addErr(fieldPath, "INVALID_DATE_FORMAT", err.Error())
			} else {
				units.year = units.year || u.year
				units.month = units.month || u.month
				units.day = units.day || u.day
			}
		case SegmentField:
			src := strings.TrimSpace(seg.Source)
			if src == "" {
				addErr(fieldPath, "EMPTY_FIELD_SOURCE", "field segment requires a source name")
			} else {
				fieldSourceSet[src] = struct{}{}
				if seg.InKey {
					keyFieldSet[src] = struct{}{}
				}
				if sources != nil && !sources.Has(src) {
					addErr(fieldPath, "UNKNOWN_FIELD_SOURCE", fmt.Sprintf("unknown field source %q", src))
				}
			}
		case SegmentDisk:
			syms, err := resolveDiskSymbols(seg.Kind, seg.Symbols)
			if err != nil {
				addErr(fieldPath, "INVALID_DISK", err.Error())
			} else {
				tier0Disks = append(tier0Disks, compiledDisk{kind: seg.Kind, symbols: syms})
				diskIndices = append(diskIndices, i)
			}
		default:
			addErr(fieldPath, "INVALID_SEGMENT_TYPE", fmt.Sprintf("unsupported segment type %q", seg.Type))
		}
	}

	if len(tier0Disks) == 0 {
		addErr("segments", "NO_DISKS", "at least one disk segment is required")
	}

	// D7 Period Hierarchy Guard: period must never be finer than displayed date units.
	if def.Period != nil {
		switch *def.Period {
		case PeriodYear:
			if !units.year {
				addErr("period", "PERIOD_DATE_MISMATCH", "year period requires a year date segment (yyyy or yy)")
			}
		case PeriodMonth:
			if !units.year || !units.month {
				addErr("period", "PERIOD_DATE_MISMATCH", "month period requires year and month date segments")
			}
		case PeriodDay:
			if !units.year || !units.month || !units.day {
				addErr("period", "PERIOD_DATE_MISMATCH", "day period requires year, month, and day date segments")
			}
		default:
			addErr("period", "INVALID_PERIOD", fmt.Sprintf("unsupported period %q", *def.Period))
		}
	}

	var tiers []compiledTier
	if len(tier0Disks) > 0 {
		c0, err := computeTierCapacity(tier0Disks)
		if err != nil {
			addErr("segments", "CAPACITY_OVERFLOW", err.Error())
		} else {
			tiers = append(tiers, compiledTier{disks: tier0Disks, capacity: c0})
		}
	}

	for ti, ot := range def.OverflowTiers {
		tPath := fmt.Sprintf("overflowTiers[%d]", ti)
		if len(ot.Disks) == 0 {
			addErr(tPath, "EMPTY_OVERFLOW_TIER", "overflow tier must define at least one disk")
			continue
		}
		var disks []compiledDisk
		validTier := true
		for di, ds := range ot.Disks {
			syms, err := resolveDiskSymbols(ds.Kind, ds.Symbols)
			if err != nil {
				addErr(fmt.Sprintf("%s.disks[%d]", tPath, di), "INVALID_DISK", err.Error())
				validTier = false
			} else {
				disks = append(disks, compiledDisk{kind: ds.Kind, symbols: syms})
			}
		}
		if validTier {
			c, err := computeTierCapacity(disks)
			if err != nil {
				addErr(tPath, "CAPACITY_OVERFLOW", err.Error())
			} else {
				tiers = append(tiers, compiledTier{disks: disks, capacity: c})
			}
		}
	}

	// Static pairwise disjointness proof across Tier 0 and all OverflowTiers.
	for i := 0; i < len(tiers); i++ {
		for j := i + 1; j < len(tiers); j++ {
			if ok, code := provePairwiseDisjoint(tiers[i], tiers[j]); !ok {
				addErr(
					fmt.Sprintf("overflowTiers[%d]", j-1),
					code,
					fmt.Sprintf("tier %d and tier %d are not statically disjoint and could produce duplicate numbers", i, j),
				)
			}
		}
	}

	var startOffset int64
	if len(tiers) > 0 && def.Start != "" {
		off, err := parseStartOffset(def.Start, tiers[0].disks)
		if err != nil {
			addErr("start", "INVALID_START", err.Error())
		} else {
			startOffset = off
		}
	}

	// Warning thresholds validation.
	threshSet := map[int]struct{}{}
	thresholds := make([]int, 0, len(def.WarningThresholds))
	for i, pct := range def.WarningThresholds {
		if pct < 1 || pct > 100 {
			addErr(fmt.Sprintf("warningThresholds[%d]", i), "INVALID_THRESHOLD", "warning threshold must be in 1..100")
			continue
		}
		if _, dup := threshSet[pct]; dup {
			addErr(fmt.Sprintf("warningThresholds[%d]", i), "DUPLICATE_THRESHOLD", fmt.Sprintf("duplicate threshold %d", pct))
			continue
		}
		threshSet[pct] = struct{}{}
		thresholds = append(thresholds, pct)
	}
	sort.Ints(thresholds)

	var capacity, tier0Rem, effCap int64
	if len(tiers) > 0 {
		capacity = tiers[0].capacity
		tier0Rem = capacity - startOffset
		effCap = tier0Rem
		for _, t := range tiers[1:] {
			if effCap > math.MaxInt64-t.capacity {
				addErr("overflowTiers", "CAPACITY_OVERFLOW", "combined effective capacity overflows int64")
				break
			}
			effCap += t.capacity
		}
	}

	rep.Capacity = capacity
	rep.EffectiveCapacity = effCap

	if !rep.Valid {
		return nil, rep
	}

	keyFields := make([]string, 0, len(keyFieldSet))
	for k := range keyFieldSet {
		keyFields = append(keyFields, k)
	}
	sort.Strings(keyFields)

	fieldSources := make([]string, 0, len(fieldSourceSet))
	for k := range fieldSourceSet {
		fieldSources = append(fieldSources, k)
	}
	sort.Strings(fieldSources)

	ct := &CompiledTemplate{
		Def:               def,
		tiers:             tiers,
		diskSegIndices:    diskIndices,
		keyFields:         keyFields,
		fieldSources:      fieldSources,
		startOffset:       startOffset,
		tier0Remaining:    tier0Rem,
		capacity:          capacity,
		effectiveCapacity: effCap,
		thresholds:        thresholds,
	}
	ct.structureHash = ct.computeStructureHash()
	rep.StructureHash = ct.structureHash

	// Render preview samples: start samples + every tier boundary transition!
	sampleTime := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	sampleFields := make(map[string]string, len(fieldSources))
	for _, src := range fieldSources {
		sampleFields[src] = sources.SampleValue(src)
	}
	sampleCount := min(int64(3), ct.effectiveCapacity)
	for off := int64(0); off < sampleCount; off++ {
		if rendered, _, err := ct.Render(off, sampleTime, sampleFields); err == nil {
			rep.StartSamples = append(rep.StartSamples, rendered)
		}
	}
	cum := ct.tier0Remaining
	for ti := 1; ti < len(ct.tiers); ti++ {
		lastPrev, _, err1 := ct.Render(cum-1, sampleTime, sampleFields)
		firstNext, _, err2 := ct.Render(cum, sampleTime, sampleFields)
		if err1 == nil && err2 == nil {
			rep.TierBoundarySamples = append(rep.TierBoundarySamples, TierBoundarySample{
				FromTier:  ti - 1,
				ToTier:    ti,
				LastCode:  lastPrev,
				FirstCode: firstNext,
			})
		}
		cum += ct.tiers[ti].capacity
	}

	return ct, rep
}

func (ct *CompiledTemplate) computeStructureHash() string {
	type diskDesc struct {
		Kind    DiskKind `json:"k"`
		Symbols []string `json:"s,omitempty"`
	}
	t0 := make([]diskDesc, len(ct.tiers[0].disks))
	for i, d := range ct.tiers[0].disks {
		dd := diskDesc{Kind: d.kind}
		if d.kind == DiskCustom {
			dd.Symbols = d.symbols
		}
		t0[i] = dd
	}
	periodStr := ""
	if ct.Def.Period != nil {
		periodStr = string(*ct.Def.Period)
	}
	payload := struct {
		Tier0       []diskDesc `json:"t0"`
		KeyFields   []string   `json:"kf,omitempty"`
		Period      string     `json:"p,omitempty"`
		StartOffset int64      `json:"so,omitempty"`
		TierEpoch   int        `json:"te,omitempty"`
	}{
		Tier0:       t0,
		KeyFields:   ct.keyFields,
		Period:      periodStr,
		StartOffset: ct.startOffset,
		TierEpoch:   ct.Def.TierEpoch,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:4]) // 8 hex chars
}

// StructureHash returns the 8-character hex structural fingerprint.
func (ct *CompiledTemplate) StructureHash() string { return ct.structureHash }

// Capacity returns Tier 0 raw capacity.
func (ct *CompiledTemplate) Capacity() int64 { return ct.capacity }

// EffectiveCapacity returns total remaining capacity from Start across all tiers.
func (ct *CompiledTemplate) EffectiveCapacity() int64 { return ct.effectiveCapacity }

// CounterKey builds the bounded (<= 128 chars) counter key:
// sn:{name}:{hash8}[:{keyHash32}].
func (ct *CompiledTemplate) CounterKey(keyValues map[string]string) string {
	base := "sn:" + ct.Def.Name + ":" + ct.structureHash
	if len(ct.keyFields) == 0 {
		return base
	}
	parts := make([]string, len(ct.keyFields))
	for i, kf := range ct.keyFields {
		parts[i] = kf + "=" + keyValues[kf]
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return base + ":" + hex.EncodeToString(sum[:16]) // 32 hex chars
}

// PeriodKey formats the reset period key for localTime.
func (ct *CompiledTemplate) PeriodKey(localTime time.Time) string {
	if ct.Def.Period == nil {
		return ""
	}
	switch *ct.Def.Period {
	case PeriodDay:
		return localTime.Format("2006-01-02")
	case PeriodMonth:
		return localTime.Format("2006-01")
	case PeriodYear:
		return localTime.Format("2006")
	default:
		return ""
	}
}

// Render maps a 0-based logical offset into its rendered serial number and tier
// index via the single int64 segmented bijection.
func (ct *CompiledTemplate) Render(offset int64, localTime time.Time, fieldTexts map[string]string) (string, int, error) {
	if offset < 0 {
		return "", 0, ErrInvalid
	}
	if offset >= ct.effectiveCapacity {
		if ct.Def.OverflowPolicy == OverflowWrap {
			offset = offset % ct.effectiveCapacity
		} else {
			return "", 0, fmt.Errorf("%w: dispenser %q exhausted effective capacity %d", ErrOverflow, ct.Def.Name, ct.effectiveCapacity)
		}
	}

	var tierIdx int
	var raw int64
	if offset < ct.tier0Remaining {
		tierIdx = 0
		raw = ct.startOffset + offset
	} else {
		rem := offset - ct.tier0Remaining
		for ti := 1; ti < len(ct.tiers); ti++ {
			if rem < ct.tiers[ti].capacity {
				tierIdx = ti
				raw = rem
				break
			}
			rem -= ct.tiers[ti].capacity
		}
	}

	tier := ct.tiers[tierIdx]
	digits := make([]string, len(tier.disks))
	for i := len(tier.disks) - 1; i >= 0; i-- {
		radix := int64(len(tier.disks[i].symbols))
		digits[i] = tier.disks[i].symbols[raw%radix]
		raw /= radix
	}

	// Render segments: same-width tiers map 1:1 onto DiskSegment positions (so
	// carry ripples transparently across dividers like A00-Test-Z99 -> A01-Test-A00).
	// Different-width overflow tiers emit extra disks at the last disk slot (or
	// stop once exhausted if narrower).
	var sb strings.Builder
	diskPos := 0
	lastDiskSegIdx := ct.diskSegIndices[len(ct.diskSegIndices)-1]
	for idx, seg := range ct.Def.Segments {
		switch seg.Type {
		case SegmentLiteral:
			sb.WriteString(seg.Value)
		case SegmentDate:
			sb.WriteString(formatDateSegment(localTime, seg.Format))
		case SegmentField:
			sb.WriteString(fieldTexts[seg.Source])
		case SegmentDisk:
			if len(digits) == len(ct.diskSegIndices) {
				sb.WriteString(digits[diskPos])
				diskPos++
			} else {
				if diskPos < len(digits) {
					sb.WriteString(digits[diskPos])
					diskPos++
				}
				if idx == lastDiskSegIdx {
					for diskPos < len(digits) {
						sb.WriteString(digits[diskPos])
						diskPos++
					}
				}
			}
		}
	}
	return sb.String(), tierIdx, nil
}

// overflowTiersPrefixMatches reports whether nextTiers is a pure tail-append of
// oldTiers (or identical), allowing zero-downtime live expansion on the same
// sequence counter without changing StructureHash.
func overflowTiersPrefixMatches(oldTiers, nextTiers []OverflowTier) bool {
	if len(nextTiers) < len(oldTiers) {
		return false
	}
	for i := range oldTiers {
		if len(oldTiers[i].Disks) != len(nextTiers[i].Disks) {
			return false
		}
		for j := range oldTiers[i].Disks {
			a, b := oldTiers[i].Disks[j], nextTiers[i].Disks[j]
			if a.Kind != b.Kind || !slices.Equal(a.Symbols, b.Symbols) {
				return false
			}
		}
	}
	return true
}
