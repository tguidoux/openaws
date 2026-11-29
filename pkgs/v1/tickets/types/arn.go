package types

import (
	"fmt"
	"strings"
)

// Resource types addressable by ARN (arn:<partition>:tickets:<region>:<account>:<type>/<id>).
const (
	ResourceWorkspace = "workspace"
	ResourceTeam      = "team"
	ResourceIssue     = "issue"
	ResourceProject   = "project"
	ResourceCycle     = "cycle"
	ResourceWebhook   = "webhook"
	ResourceMember    = "member"
	ResourceLabel     = "label"
)

// Account holds the account/region identity used to build ARNs.
type Account struct {
	Partition string
	Region    string
	AccountID string
}

func (a Account) partition() string {
	if a.Partition == "" {
		return "aws"
	}
	return a.Partition
}

// ARN returns the ARN of a resource.
func (a Account) ARN(resourceType, id string) string {
	return fmt.Sprintf("arn:%s:%s:%s:%s:%s/%s", a.partition(), ServiceName, a.Region, a.AccountID, resourceType, id)
}

// ParseARN splits an OpenTickets ARN into its resource type and ID. It
// rejects ARNs of other services, regions or accounts.
func (a Account) ParseARN(arn string) (resourceType, id string, err error) {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) != 6 || parts[0] != "arn" || parts[2] != ServiceName {
		return "", "", NewValidationError("Invalid resource ARN %q", arn)
	}
	if parts[1] != a.partition() || parts[3] != a.Region || parts[4] != a.AccountID {
		return "", "", NewNotFound("Resource", arn)
	}
	resourceType, id, ok := strings.Cut(parts[5], "/")
	if !ok || resourceType == "" || id == "" {
		return "", "", NewValidationError("Invalid resource ARN %q", arn)
	}
	return resourceType, id, nil
}
