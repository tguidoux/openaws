package middleware

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ErrChunkSignature is returned by a chunked reader when a chunk or trailer
// signature does not match.
var ErrChunkSignature = errors.New("the chunk signature does not match")

// ErrMalformedChunk is returned by a chunked reader on invalid aws-chunked
// framing.
var ErrMalformedChunk = errors.New("malformed aws-chunked encoding")

const (
	chunkAlgorithm   = "AWS4-HMAC-SHA256-PAYLOAD"
	trailerAlgorithm = "AWS4-HMAC-SHA256-TRAILER"
	emptySHA256      = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	maxChunkSize     = 16 << 20
)

// ChunkedReader decodes an aws-chunked request body (Content-Encoding:
// aws-chunked) and, for the signed STREAMING-AWS4-HMAC-SHA256-PAYLOAD modes,
// verifies every chunk signature and the trailer signature. Trailing headers
// (x-amz-checksum-*) are available from Trailers once the body is read.
type ChunkedReader struct {
	r        *bufio.Reader
	info     *SigV4Info
	signed   bool
	trailer  bool
	prevSig  string
	buf      []byte
	done     bool
	err      error
	trailers map[string]string
}

// NewChunkedReader returns a reader over the decoded payload of an
// aws-chunked body. mode is the X-Amz-Content-Sha256 value; info carries the
// seed signature (SigV4FromContext) and is required for signed modes.
func NewChunkedReader(body io.Reader, mode string, info *SigV4Info) (*ChunkedReader, error) {
	c := &ChunkedReader{r: bufio.NewReader(body), info: info, trailers: map[string]string{}}
	switch mode {
	case StreamingSignedPayload:
		c.signed = true
	case StreamingSignedPayloadTrailer:
		c.signed, c.trailer = true, true
	case StreamingUnsignedPayloadTrailer:
		c.trailer = true
	default:
		return nil, fmt.Errorf("unsupported streaming mode %q", mode)
	}
	if c.signed {
		if info == nil {
			return nil, errors.New("signed aws-chunked payload without SigV4 details")
		}
		c.prevSig = info.Signature
	}
	return c, nil
}

// Trailers returns the trailing headers (lowercase names), complete once
// Read has returned io.EOF.
func (c *ChunkedReader) Trailers() map[string]string { return c.trailers }

// Read implements io.Reader.
func (c *ChunkedReader) Read(p []byte) (int, error) {
	for len(c.buf) == 0 {
		if c.err != nil {
			return 0, c.err
		}
		if c.done {
			return 0, io.EOF
		}
		c.err = c.nextChunk()
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

func (c *ChunkedReader) readLine() (string, error) {
	line, err := c.r.ReadString('\n')
	if err != nil {
		if err == io.EOF {
			return "", ErrMalformedChunk
		}
		return "", err
	}
	if !strings.HasSuffix(line, "\r\n") {
		return "", ErrMalformedChunk
	}
	return strings.TrimSuffix(line, "\r\n"), nil
}

func (c *ChunkedReader) nextChunk() error {
	header, err := c.readLine()
	if err != nil {
		return err
	}
	sizeHex, ext, _ := strings.Cut(header, ";")
	size, err := strconv.ParseInt(strings.TrimSpace(sizeHex), 16, 64)
	if err != nil || size < 0 || size > maxChunkSize {
		return ErrMalformedChunk
	}
	sig := ""
	if c.signed {
		v, ok := strings.CutPrefix(ext, "chunk-signature=")
		if !ok {
			return ErrMalformedChunk
		}
		sig = v
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(c.r, data); err != nil {
		return ErrMalformedChunk
	}
	if c.signed && !c.verifyChunk(data, sig) {
		return ErrChunkSignature
	}
	if size > 0 {
		if crlf, err := c.readLine(); err != nil || crlf != "" {
			return ErrMalformedChunk
		}
		c.buf = data
		return nil
	}
	c.done = true
	return c.readTrailers()
}

func (c *ChunkedReader) verifyChunk(data []byte, sig string) bool {
	sum := sha256.Sum256(data)
	sts := strings.Join([]string{chunkAlgorithm, c.info.AmzDate, c.info.Scope, c.prevSig, emptySHA256, hex.EncodeToString(sum[:])}, "\n")
	want := hex.EncodeToString(hmacSHA256(c.info.SigningKey, []byte(sts)))
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return false
	}
	c.prevSig = sig
	return true
}

// readTrailers reads the trailing headers after the final chunk and checks
// the trailer signature (signed trailer mode).
func (c *ChunkedReader) readTrailers() error {
	var canonical bytes.Buffer
	trailerSig := ""
	for {
		line, err := c.readLine()
		if err != nil {
			if !c.trailer && errors.Is(err, ErrMalformedChunk) {
				// Some clients end the body right after the final chunk.
				return nil
			}
			return err
		}
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return ErrMalformedChunk
		}
		name = strings.ToLower(strings.TrimSpace(name))
		value = strings.TrimSpace(value)
		if name == "x-amz-trailer-signature" {
			trailerSig = value
			continue
		}
		c.trailers[name] = value
		canonical.WriteString(name + ":" + value + "\n")
	}
	if c.signed && c.trailer {
		sum := sha256.Sum256(canonical.Bytes())
		sts := strings.Join([]string{trailerAlgorithm, c.info.AmzDate, c.info.Scope, c.prevSig, hex.EncodeToString(sum[:])}, "\n")
		want := hex.EncodeToString(hmacSHA256(c.info.SigningKey, []byte(sts)))
		if !hmac.Equal([]byte(want), []byte(trailerSig)) {
			return ErrChunkSignature
		}
	}
	return nil
}

// ChunkSignature computes an aws-chunked chunk signature (for clients and
// tests).
func ChunkSignature(info *SigV4Info, prevSig string, data []byte) string {
	sum := sha256.Sum256(data)
	sts := strings.Join([]string{chunkAlgorithm, info.AmzDate, info.Scope, prevSig, emptySHA256, hex.EncodeToString(sum[:])}, "\n")
	return hex.EncodeToString(hmacSHA256(info.SigningKey, []byte(sts)))
}
