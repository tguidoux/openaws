package eval

import (
	"strconv"
	"unicode/utf16"
)

// DefaultHashVersion is the hashing algorithm OpenFlags writes into every
// compiled rule. Rules without a hashVersion use version 1, like GrowthBook.
const DefaultHashVersion = 2

// Hash maps seed+value to a deterministic number in [0, 1) using the
// GrowthBook algorithms. Version 2 (unbiased) is
// fnv1a32(str(fnv1a32(seed+value))) % 10000 / 10000; version 1 (legacy) is
// fnv1a32(value+seed) % 1000 / 1000. The same user always lands in the same
// bucket for a given seed, so rollouts and experiment assignments are sticky
// without any stored state. ok is false for unknown versions.
func Hash(seed, value string, version int) (n float64, ok bool) {
	switch version {
	case 2:
		inner := fnv1a32(seed + value)
		return float64(fnv1a32(strconv.FormatUint(uint64(inner), 10))%10000) / 10000, true
	case 1:
		return float64(fnv1a32(value+seed)%1000) / 1000, true
	default:
		return 0, false
	}
}

// fnv1a32 hashes the UTF-16 code units of s (like JavaScript's
// charCodeAt), so non-ASCII ids hash the same as in the GrowthBook SDKs.
func fnv1a32(s string) uint32 {
	h := uint32(0x811c9dc5)
	for _, unit := range utf16.Encode([]rune(s)) {
		h ^= uint32(unit)
		h *= 16777619
	}
	return h
}

// Range is a half-open [start, end) range of the hash space, encoded as a
// two-element JSON array like GrowthBook.
type Range [2]float64

// InRange reports whether n is inside r.
func InRange(n float64, r Range) bool { return n >= r[0] && n < r[1] }

// EqualWeights splits 1 evenly between n variations.
func EqualWeights(n int) []float64 {
	if n <= 0 {
		return []float64{}
	}
	out := make([]float64, n)
	for i := range out {
		out[i] = 1 / float64(n)
	}
	return out
}

// BucketRanges splits the hash space between variations. coverage (0..1) is
// the fraction of users included; weights must have one entry per variation
// and sum to ~1, otherwise an even split is used.
func BucketRanges(numVariations int, coverage float64, weights []float64) []Range {
	if coverage < 0 {
		coverage = 0
	} else if coverage > 1 {
		coverage = 1
	}
	equal := EqualWeights(numVariations)
	if len(weights) != numVariations {
		weights = equal
	}
	total := 0.0
	for _, w := range weights {
		total += w
	}
	if total < 0.99 || total > 1.01 {
		weights = equal
	}
	ranges := make([]Range, len(weights))
	cumulative := 0.0
	for i, w := range weights {
		// The explicit conversion stops the compiler from fusing this into an
		// FMA, whose rounding differs from JavaScript's at range boundaries.
		ranges[i] = Range{cumulative, cumulative + float64(coverage*w)}
		cumulative += w
	}
	return ranges
}

// ChooseVariation returns the index of the range containing n, or -1 when n
// is outside every range (the user is not covered by the experiment).
func ChooseVariation(n float64, ranges []Range) int {
	for i, r := range ranges {
		if InRange(n, r) {
			return i
		}
	}
	return -1
}

// InNamespace reports whether hashValue falls inside the namespace
// [name, start, end), so mutually exclusive experiments never share users.
func InNamespace(hashValue string, ns Namespace) bool {
	n, _ := Hash("__"+ns.Name, hashValue, 1)
	return n >= ns.Start && n < ns.End
}
