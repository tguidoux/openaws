package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
)

// runPutOIDCJWKS calls the OpenIAM PutOpenIDConnectProviderJWKS extension,
// signed with SigV4 and the default AWS credential chain.
func runPutOIDCJWKS(ctx context.Context, args []string, out io.Writer, stdin io.Reader, getenv func(string) string) error {
	fs := flag.NewFlagSet("iam put-oidc-jwks", flag.ContinueOnError)
	endpoint := fs.String("endpoint", firstNonEmpty(getenv("AWS_ENDPOINT_URL_IAM"), getenv("AWS_ENDPOINT_URL")), "OpenIAM API endpoint ($AWS_ENDPOINT_URL_IAM, $AWS_ENDPOINT_URL)")
	providerARN := fs.String("provider-arn", "", "OpenID Connect provider ARN")
	jwksFile := fs.String("jwks-file", "", "JWKS document file, - for stdin (an empty document removes the uploaded keys)")
	region := fs.String("region", "", "SigV4 region (default: the AWS configuration, else us-east-1)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *endpoint == "" || *providerARN == "" || *jwksFile == "" {
		return errors.New("--endpoint, --provider-arn and --jwks-file are required")
	}
	var jwks []byte
	var err error
	if *jwksFile == "-" {
		jwks, err = io.ReadAll(io.LimitReader(stdin, 1<<20))
	} else {
		jwks, err = os.ReadFile(*jwksFile)
	}
	if err != nil {
		return fmt.Errorf("reading the JWKS: %w", err)
	}

	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("loading AWS credentials: %w", err)
	}
	if *region != "" {
		cfg.Region = *region
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	creds, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return fmt.Errorf("loading AWS credentials: %w", err)
	}

	body := url.Values{
		"Action": {"PutOpenIDConnectProviderJWKS"}, "Version": {"2010-05-08"},
		"OpenIDConnectProviderArn": {*providerARN}, "JWKS": {strings.TrimSpace(string(jwks))},
	}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(*endpoint, "/")+"/", strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	sum := sha256.Sum256([]byte(body))
	payloadHash := hex.EncodeToString(sum[:])
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, payloadHash, "iam", cfg.Region, time.Now()); err != nil {
		return fmt.Errorf("signing the request: %w", err)
	}
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("OpenIAM returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if strings.TrimSpace(string(jwks)) == "" {
		_, err = fmt.Fprintf(out, "Removed the uploaded signing keys of %s: keys are fetched from the issuer.\n", *providerARN)
	} else {
		_, err = fmt.Fprintf(out, "Uploaded the signing keys of %s.\n", *providerARN)
	}
	return err
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
