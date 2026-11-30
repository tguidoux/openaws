package ecr

import (
	"encoding/json"
	"time"
)

// Time is a timestamp encoded as epoch seconds (a JSON number), the ECR
// wire format (AWS JSON 1.1 without a timestampFormat trait defaults to
// epoch-seconds).
type Time struct{ time.Time }

// NewTime wraps t.
func NewTime(t time.Time) *Time { return &Time{t.UTC()} }

// MarshalJSON implements json.Marshaler.
func (t Time) MarshalJSON() ([]byte, error) {
	return json.Marshal(float64(t.UnixNano()) / 1e9)
}

// UnmarshalJSON implements json.Unmarshaler. It accepts epoch seconds and
// ISO 8601 strings.
func (t *Time) UnmarshalJSON(data []byte) error {
	var f float64
	if err := json.Unmarshal(data, &f); err == nil {
		t.Time = time.Unix(int64(f), int64((f-float64(int64(f)))*1e9))
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	parsed, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return err
	}
	t.Time = parsed
	return nil
}
