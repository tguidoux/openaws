package tickets

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// Limits of the API members (validated on every Create/Update).
const (
	MaxNameLength        = 256
	MaxTitleLength       = 512
	MaxDescriptionLength = 100_000
	MaxCommentLength     = 50_000
	MaxLabelsPerIssue    = 50
	MaxSubIssueDepth     = 10
	MaxBatchSize         = 50
)

var (
	teamKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,6}$`)
	urlKeyRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	colorRe   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	emailRe   = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

func validateRequired(field, value string, max int) error {
	if strings.TrimSpace(value) == "" {
		return types.NewValidationError("1 validation error detected: Value at '%s' failed to satisfy constraint: Member must not be null", field)
	}
	return validateLength(field, value, max)
}

func validateLength(field, value string, max int) error {
	if utf8.RuneCountInString(value) > max {
		return types.NewValidationError("1 validation error detected: Value at '%s' failed to satisfy constraint: Member must have length less than or equal to %d", field, max)
	}
	return nil
}

func validateEnum(field, value string, allowed []string) error {
	if !slices.Contains(allowed, value) {
		return types.NewValidationError("1 validation error detected: Value '%s' at '%s' failed to satisfy constraint: Member must satisfy enum value set: [%s]", value, field, strings.Join(allowed, ", "))
	}
	return nil
}

func validateColor(field, value string) error {
	if value != "" && !colorRe.MatchString(value) {
		return types.NewValidationError("%s must be a hex color like #5e6ad2, got %q", field, value)
	}
	return nil
}

// validateDate checks a calendar date (YYYY-MM-DD), the format used by
// Linear for due/target dates.
func validateDate(field, value string) error {
	if value == "" {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, value); err != nil {
		return types.NewValidationError("%s must be a date in YYYY-MM-DD format, got %q", field, value)
	}
	return nil
}

func validateTeamKey(key string) error {
	if !teamKeyRe.MatchString(key) {
		return types.NewValidationError("Key must be 1-7 characters, start with an uppercase letter and contain only A-Z and 0-9, got %q", key)
	}
	return nil
}

func validateURLKey(key string) error {
	if !urlKeyRe.MatchString(key) {
		return types.NewValidationError("UrlKey must be 1-48 lowercase letters, digits or dashes, got %q", key)
	}
	return nil
}

func validateEmail(email string) error {
	if !emailRe.MatchString(email) || len(email) > 320 {
		return types.NewValidationError("Email %q is not a valid email address", email)
	}
	return nil
}

func validateWebhookURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return types.NewValidationError("Url must be an absolute http(s) URL, got %q", raw)
	}
	return nil
}

func validateEstimate(v *int) error {
	if v != nil && (*v < 0 || *v > 1000) {
		return types.NewValidationError("Estimate must be between 0 and 1000, got %d", *v)
	}
	return nil
}

// slugify turns a name into a URL key ("My Team" -> "my-team").
func slugify(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case b.Len() > 0 && !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.TrimSuffix(b.String(), "-")
	if len(out) > 48 {
		out = strings.TrimSuffix(out[:48], "-")
	}
	if out == "" {
		out = "workspace"
	}
	return out
}

// dedupe returns values without duplicates or empty strings, keeping order.
func dedupe(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, v := range values {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func strOr(p *string, def string) string {
	if p == nil {
		return def
	}
	return *p
}

func intStr(p *int) string {
	if p == nil {
		return ""
	}
	return fmt.Sprint(*p)
}
