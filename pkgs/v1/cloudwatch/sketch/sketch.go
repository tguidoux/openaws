// Package sketch is a mergeable, log-bucketed quantile sketch (DDSketch
// family). Its bucket mapping is identical to the Datadog agent's
// (pkg/util/quantile: relative accuracy 1/128, minimum value 1e-9), so
// Datadog distribution sketches are imported bin for bin and percentiles
// computed from merged sketches stay within ~1% relative error.
package sketch

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

const (
	eps        = 1.0 / 128.0
	minValue   = 1e-9
	maxKey     = math.MaxInt16
	infKey     = maxKey + 1
	defaultCap = 4096
)

var (
	gamma   = 1 + 2*eps
	lnGamma = math.Log1p(2 * eps)
	bias    = -int(math.Floor(math.Log(minValue)/lnGamma)) + 1
	normMin = math.Pow(gamma, float64(1-bias))
)

// Sketch counts samples per logarithmic bucket. Counts are float64 so
// weighted samples (CloudWatch Values/Counts) are exact. The zero value is
// not usable; call New.
type Sketch struct {
	bins map[int32]float64
}

// New returns an empty sketch.
func New() *Sketch { return &Sketch{bins: map[int32]float64{}} }

// Key returns the bucket of v (Datadog agent mapping).
func Key(v float64) int32 {
	switch {
	case math.IsNaN(v):
		return 0
	case v < 0:
		return -Key(-v)
	case v < normMin:
		return 0
	}
	i := int(math.RoundToEven(math.Log(v)/lnGamma)) + bias
	if i > maxKey {
		return infKey
	}
	if i < 1 {
		return 1
	}
	return int32(i)
}

// Value returns the representative value of bucket k.
func Value(k int32) float64 {
	switch {
	case k < 0:
		return -Value(-k)
	case k == 0:
		return 0
	case k >= infKey:
		return math.Inf(1)
	}
	return math.Pow(gamma, float64(int(k)-bias))
}

// Add records weight samples of value v.
func (s *Sketch) Add(v, weight float64) {
	if weight <= 0 || math.IsNaN(v) {
		return
	}
	s.bins[Key(v)] += weight
	s.compact()
}

// AddBin adds weight to bucket k directly (used to import Datadog sketches).
func (s *Sketch) AddBin(k int32, weight float64) {
	if weight <= 0 {
		return
	}
	s.bins[k] += weight
	s.compact()
}

// Merge adds every bucket of o into s.
func (s *Sketch) Merge(o *Sketch) {
	if o == nil {
		return
	}
	for k, n := range o.bins {
		s.bins[k] += n
	}
	s.compact()
}

// Clone returns a deep copy.
func (s *Sketch) Clone() *Sketch {
	c := &Sketch{bins: make(map[int32]float64, len(s.bins))}
	for k, n := range s.bins {
		c.bins[k] = n
	}
	return c
}

// Count returns the total weight.
func (s *Sketch) Count() float64 {
	var n float64
	for _, c := range s.bins {
		n += c
	}
	return n
}

// Bins returns the number of non-empty buckets.
func (s *Sketch) Bins() int { return len(s.bins) }

// Quantile returns the approximate q-th quantile (q in [0,1]).
func (s *Sketch) Quantile(q float64) float64 {
	keys := s.sortedKeys()
	if len(keys) == 0 {
		return math.NaN()
	}
	q = math.Max(0, math.Min(1, q))
	total := s.Count()
	rank := q * total
	var cum float64
	for _, k := range keys {
		cum += s.bins[k]
		if cum >= rank && cum > 0 {
			return Value(k)
		}
	}
	return Value(keys[len(keys)-1])
}

// CountBetween returns the approximate weight of samples in [lo, hi]
// (bucket-level precision), used for trimmed statistics.
func (s *Sketch) CountBetween(lo, hi float64) float64 {
	var n float64
	for k, c := range s.bins {
		v := Value(k)
		if v >= lo && v <= hi {
			n += c
		}
	}
	return n
}

// SumBetween returns the approximate sum of samples in [lo, hi].
func (s *Sketch) SumBetween(lo, hi float64) float64 {
	var sum float64
	for k, c := range s.bins {
		v := Value(k)
		if v >= lo && v <= hi {
			sum += v * c
		}
	}
	return sum
}

func (s *Sketch) sortedKeys() []int32 {
	keys := make([]int32, 0, len(s.bins))
	for k := range s.bins {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// compact keeps the sketch bounded by folding the lowest buckets together
// (like the Datadog agent), which only loses accuracy on the lowest values.
func (s *Sketch) compact() {
	if len(s.bins) <= defaultCap {
		return
	}
	keys := s.sortedKeys()
	excess := len(keys) - defaultCap
	target := keys[excess]
	for _, k := range keys[:excess] {
		s.bins[target] += s.bins[k]
		delete(s.bins, k)
	}
}

// wire is the JSON form: parallel sorted key/count arrays.
type wire struct {
	K []int32   `json:"k"`
	N []float64 `json:"n"`
}

// MarshalJSON implements json.Marshaler.
func (s *Sketch) MarshalJSON() ([]byte, error) {
	keys := s.sortedKeys()
	w := wire{K: keys, N: make([]float64, len(keys))}
	for i, k := range keys {
		w.N[i] = s.bins[k]
	}
	return json.Marshal(w)
}

// UnmarshalJSON implements json.Unmarshaler.
func (s *Sketch) UnmarshalJSON(b []byte) error {
	var w wire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	if len(w.K) != len(w.N) {
		return fmt.Errorf("sketch: %d keys but %d counts", len(w.K), len(w.N))
	}
	s.bins = make(map[int32]float64, len(w.K))
	for i, k := range w.K {
		s.bins[k] += w.N[i]
	}
	return nil
}
