package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// CheckMembers rejects a JSON body whose top-level members collide when
// compared case-insensitively ({"DeploymentId":…,"deploymentid":…}).
// encoding/json matches struct fields case-insensitively and keeps the last
// match, so such a body could name one resource for authorization and act on
// another.
func CheckMembers(body []byte) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil
	}
	seen := map[string]bool{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := keyTok.(string)
		folded := strings.ToLower(key)
		if seen[folded] {
			return fmt.Errorf("duplicate member %q", key)
		}
		seen[folded] = true
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return err
		}
	}
	return nil
}

// RequestMembers are the members naming the resources of a request, decoded
// exactly as the action handlers decode them.
type RequestMembers struct {
	ApplicationName      string
	DeploymentGroupName  string
	DeploymentConfigName string
	DeploymentId         string
	ResourceArn          string
	// AutoApprove is the CreateDeployment "autoApprove" extension member.
	AutoApprove bool
}

// DecodeMembers decodes the resource members of a request body.
func DecodeMembers(body []byte) (RequestMembers, error) {
	var m RequestMembers
	if err := CheckMembers(body); err != nil {
		return m, err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return m, nil
	}
	err := json.Unmarshal(body, &m)
	return m, err
}
