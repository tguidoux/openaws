package ui

import (
	"encoding/json"
	"io"
)

func jsonMarshal(w io.Writer, v any) error {
	return json.NewEncoder(w).Encode(v)
}
