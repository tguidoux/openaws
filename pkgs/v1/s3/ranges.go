package s3

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// ByteRange is a parsed "bytes=" range (a single range, like S3).
type ByteRange struct {
	// Start is the first byte (-1 for a suffix range).
	Start int64
	// End is the last byte (-1 for an open range).
	End int64
	// Suffix is the length of a suffix range (bytes=-N).
	Suffix int64
}

// ParseRange parses a Range / x-amz-copy-source-range header. ok is false
// when the header is not a single byte range: S3 then ignores Range.
func ParseRange(header string) (*ByteRange, bool) {
	spec, found := strings.CutPrefix(strings.TrimSpace(header), "bytes=")
	if !found || strings.Contains(spec, ",") {
		return nil, false
	}
	first, last, found := strings.Cut(spec, "-")
	if !found {
		return nil, false
	}
	if first == "" {
		n, err := strconv.ParseInt(last, 10, 64)
		if err != nil || n < 0 {
			return nil, false
		}
		return &ByteRange{Start: -1, End: -1, Suffix: n}, true
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 {
		return nil, false
	}
	end := int64(-1)
	if last != "" {
		if end, err = strconv.ParseInt(last, 10, 64); err != nil || end < start {
			return nil, false
		}
	}
	return &ByteRange{Start: start, End: end}, true
}

var errUnsatisfiable = errors.New("range not satisfiable")

// Resolve returns the offset and length of the range in an object of size.
func (r *ByteRange) Resolve(size int64) (start, length int64, err error) {
	if r.Start < 0 {
		if r.Suffix == 0 {
			return 0, 0, errUnsatisfiable
		}
		if r.Suffix > size {
			return 0, size, nil
		}
		return size - r.Suffix, r.Suffix, nil
	}
	if r.Start >= size {
		return 0, 0, errUnsatisfiable
	}
	end := r.End
	if end < 0 || end >= size {
		end = size - 1
	}
	return r.Start, end - r.Start + 1, nil
}

// ErrInvalidRange is the S3 error of an unsatisfiable range.
func ErrInvalidRange() *Error {
	return newErr(CodeInvalidRange, http.StatusRequestedRangeNotSatisfiable, "The requested range is not satisfiable")
}

// PartRange returns the byte range of part partNumber of a multipart object
// (partNumber reads). Single-part objects only have part 1.
func (o *Object) PartRange(partNumber int) (start, length int64, err error) {
	if o.PartsCount == 0 {
		if partNumber != 1 {
			return 0, 0, ErrInvalidRange()
		}
		return 0, o.Size, nil
	}
	if partNumber < 1 || partNumber > len(o.PartSizes) {
		return 0, 0, ErrInvalidRange()
	}
	for i := 0; i < partNumber-1; i++ {
		start += o.PartSizes[i]
	}
	return start, o.PartSizes[partNumber-1], nil
}
