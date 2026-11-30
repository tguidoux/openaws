package s3

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"hash/crc32"
	"hash/crc64"
	"io"
	"strings"
)

// Checksum algorithms (x-amz-checksum-<algorithm>).
const (
	ChecksumCRC32     = "CRC32"
	ChecksumCRC32C    = "CRC32C"
	ChecksumCRC64NVME = "CRC64NVME"
	ChecksumSHA1      = "SHA1"
	ChecksumSHA256    = "SHA256"
)

// Checksum types.
const (
	ChecksumTypeFullObject = "FULL_OBJECT"
	ChecksumTypeComposite  = "COMPOSITE"
)

// ChecksumAlgorithms lists the supported algorithms.
var ChecksumAlgorithms = []string{ChecksumCRC32, ChecksumCRC32C, ChecksumCRC64NVME, ChecksumSHA1, ChecksumSHA256}

var crc64NVMETable = crc64.MakeTable(0x9a6c9329ac4bc9b5)

// NormalizeChecksumAlgorithm returns the canonical name of an algorithm, or
// "" when it is not supported.
func NormalizeChecksumAlgorithm(algo string) string {
	algo = strings.ToUpper(strings.TrimSpace(algo))
	for _, a := range ChecksumAlgorithms {
		if a == algo {
			return a
		}
	}
	return ""
}

func newChecksumHash(algo string) hash.Hash {
	switch algo {
	case ChecksumCRC32:
		return crc32.NewIEEE()
	case ChecksumCRC32C:
		return crc32.New(crc32.MakeTable(crc32.Castagnoli))
	case ChecksumCRC64NVME:
		return crc64.New(crc64NVMETable)
	case ChecksumSHA1:
		return sha1.New()
	case ChecksumSHA256:
		return sha256.New()
	}
	return nil
}

// ChecksumOf returns the base64 checksum of data (tests and clients).
func ChecksumOf(algo string, data []byte) string {
	h := newChecksumHash(algo)
	h.Write(data)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// ChecksumInput asks the engine to compute and verify a checksum while
// storing a body.
type ChecksumInput struct {
	// Algorithm is one of ChecksumAlgorithms.
	Algorithm string
	// Expected returns the base64 checksum sent by the client ("" when it
	// only asked the server to compute one). It is called after the body
	// has been read, so trailing checksums (aws-chunked trailers) work.
	Expected func() string
}

// hashingReader computes the MD5 (ETag) and an optional checksum of a body
// while it is stored.
type hashingReader struct {
	r        io.Reader
	md5      hash.Hash
	checksum hash.Hash
	n        int64
	limit    int64
}

func newHashingReader(r io.Reader, checksumAlgo string, limit int64) *hashingReader {
	h := &hashingReader{r: r, md5: md5.New(), limit: limit}
	if checksumAlgo != "" {
		h.checksum = newChecksumHash(checksumAlgo)
	}
	return h
}

func (h *hashingReader) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	h.md5.Write(p[:n])
	if h.checksum != nil {
		h.checksum.Write(p[:n])
	}
	h.n += int64(n)
	if h.limit > 0 && h.n > h.limit {
		return n, newErr(CodeEntityTooLarge, 400, "Your proposed upload exceeds the maximum allowed size")
	}
	return n, err
}

func (h *hashingReader) etag() string { return hex.EncodeToString(h.md5.Sum(nil)) }

func (h *hashingReader) checksumValue() string {
	if h.checksum == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(h.checksum.Sum(nil))
}

// compositeChecksum computes the COMPOSITE checksum of a multipart object:
// the checksum of the concatenated binary part checksums, suffixed -N.
func compositeChecksum(algo string, parts []string) (string, error) {
	h := newChecksumHash(algo)
	for _, p := range parts {
		raw, err := base64.StdEncoding.DecodeString(p)
		if err != nil {
			return "", err
		}
		h.Write(raw)
	}
	return fmt.Sprintf("%s-%d", base64.StdEncoding.EncodeToString(h.Sum(nil)), len(parts)), nil
}

// multipartETag computes the ETag of a multipart object: the MD5 of the
// concatenated binary part MD5s, suffixed -N.
func multipartETag(partETags []string) string {
	h := md5.New()
	for _, e := range partETags {
		raw, _ := hex.DecodeString(e)
		h.Write(raw)
	}
	return fmt.Sprintf("%s-%d", hex.EncodeToString(h.Sum(nil)), len(partETags))
}
