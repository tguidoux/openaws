package cloudwatch

import (
	"fmt"
	"strconv"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/sketch"
)

// Tier is one storage resolution. Every datum is merged into every tier at
// write time (raw 1-second buckets, 1-minute rollups, 1-hour rollups), so
// "compaction" is only retention: each tier drops its chunks older than its
// retention. Buckets are grouped in chunks (one kv value per series and
// chunk) to keep the number of kv operations low.
type Tier struct {
	// Name is used in kv bucket names and in metrics/docs ("raw", "1m", "1h").
	Name string
	// Resolution is the bucket width.
	Resolution time.Duration
	// ChunkSpan is the time covered by one kv value.
	ChunkSpan time.Duration
	// Retention is how long buckets are kept.
	Retention time.Duration
}

func (t Tier) bucket() string { return "cw_points_" + t.Name }

func (t Tier) chunkStart(ts time.Time) int64 {
	span := int64(t.ChunkSpan / time.Second)
	s := ts.Unix()
	return s - mod(s, span)
}

func (t Tier) bucketStart(ts time.Time) int64 {
	res := int64(t.Resolution / time.Second)
	s := ts.Unix()
	return s - mod(s, res)
}

func mod(a, b int64) int64 {
	m := a % b
	if m < 0 {
		m += b
	}
	return m
}

// chunkKey is "<account>/<seriesID>/<chunkStart>" with a zero-padded start so
// keys sort chronologically.
func chunkKey(account, seriesID string, start int64) string {
	return fmt.Sprintf("%s/%s/%016d", account, seriesID, start)
}

func parseChunkStart(key string) (int64, bool) {
	if len(key) < 16 {
		return 0, false
	}
	v, err := strconv.ParseInt(key[len(key)-16:], 10, 64)
	return v, err == nil
}

// chunk is the stored form of the buckets of one series in one chunk span.
type chunk struct {
	// B maps bucket start (unix seconds) to its aggregate.
	B map[int64]*storedAgg `json:"b"`
}

// storedAgg is the compact JSON form of model.Agg.
type storedAgg struct {
	C  float64        `json:"c"`
	S  float64        `json:"s"`
	Mn float64        `json:"mn"`
	Mx float64        `json:"mx"`
	L  float64        `json:"l"`
	LT int64          `json:"lt"`
	K  *sketch.Sketch `json:"k,omitempty"`
}

func toStored(a model.Agg) *storedAgg {
	return &storedAgg{C: a.Count, S: a.Sum, Mn: a.Min, Mx: a.Max, L: a.Last, LT: a.LastT, K: a.Sketch}
}

func (s *storedAgg) agg() model.Agg {
	return model.Agg{Count: s.C, Sum: s.S, Min: s.Mn, Max: s.Mx, Last: s.L, LastT: s.LT, Sketch: s.K}
}
