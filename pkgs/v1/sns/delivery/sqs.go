package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

// SQSOptions configures the SQS provider.
type SQSOptions struct {
	// Endpoint is the SQS API URL (e.g. "http://sqs:9324" for OpenSQS).
	// Empty uses AWS: https://sqs.<region>.amazonaws.com.
	Endpoint string
	// AccessKeyID / SecretAccessKey sign the requests (SigV4). Empty sends
	// unsigned requests (OpenSQS with auth disabled).
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	// Client overrides the HTTP client (tests).
	Client *http.Client
}

// SQS delivers to sqs subscriptions with SendMessage (AWS JSON 1.0
// protocol), so it works with OpenSQS and AWS SQS without importing either.
type SQS struct {
	opts   SQSOptions
	client *http.Client
	signer *v4.Signer
}

// NewSQS creates the SQS provider.
func NewSQS(opts SQSOptions) *SQS {
	c := opts.Client
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	return &SQS{opts: opts, client: c, signer: v4.NewSigner()}
}

// queueFromARN splits arn:aws:sqs:<region>:<account>:<name>.
func queueFromARN(arn string) (region, account, name string, err error) {
	parts := strings.Split(arn, ":")
	if len(parts) != 6 || parts[2] != "sqs" {
		return "", "", "", fmt.Errorf("invalid SQS queue ARN %q", arn)
	}
	return parts[3], parts[4], parts[5], nil
}

type sqsAttribute struct {
	DataType    string `json:"DataType"`
	StringValue string `json:"StringValue,omitempty"`
	BinaryValue []byte `json:"BinaryValue,omitempty"`
}

// Deliver implements Provider.
func (s *SQS) Deliver(ctx context.Context, msg *Message) error {
	region, account, name, err := queueFromARN(msg.Target)
	if err != nil {
		return Permanent(err)
	}
	endpoint := strings.TrimRight(s.opts.Endpoint, "/")
	if endpoint == "" {
		endpoint = "https://sqs." + region + ".amazonaws.com"
	}
	in := map[string]any{
		"QueueUrl":    endpoint + "/" + account + "/" + name,
		"MessageBody": msg.Body,
	}
	if msg.GroupID != "" {
		in["MessageGroupId"] = msg.GroupID
	}
	if msg.DeduplicationID != "" {
		in["MessageDeduplicationId"] = msg.DeduplicationID
	}
	if msg.Raw && len(msg.MessageAttributes) > 0 {
		attrs := map[string]sqsAttribute{}
		for k, a := range msg.MessageAttributes {
			if strings.HasPrefix(k, "AWS.") || len(attrs) >= 10 {
				continue
			}
			dt := a.DataType
			if strings.HasPrefix(dt, "String.Array") {
				dt = "String"
			}
			attrs[k] = sqsAttribute{DataType: dt, StringValue: a.StringValue, BinaryValue: a.BinaryValue}
		}
		if len(attrs) > 0 {
			in["MessageAttributes"] = attrs
		}
	}
	body, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/", bytes.NewReader(body))
	if err != nil {
		return Permanent(err)
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	req.Header.Set("X-Amz-Target", "AmazonSQS.SendMessage")
	if s.opts.AccessKeyID != "" {
		sum := sha256.Sum256(body)
		creds := aws.Credentials{AccessKeyID: s.opts.AccessKeyID, SecretAccessKey: s.opts.SecretAccessKey, SessionToken: s.opts.SessionToken}
		if err := s.signer.SignHTTP(ctx, creds, req, hex.EncodeToString(sum[:]), "sqs", region, time.Now()); err != nil {
			return Permanent(err)
		}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	if strings.Contains(string(respBody), "NonExistentQueue") || strings.Contains(string(respBody), "QueueDoesNotExist") {
		return Permanent(fmt.Errorf("queue %s does not exist", msg.Target))
	}
	return HTTPStatusError(resp.StatusCode, string(respBody))
}
