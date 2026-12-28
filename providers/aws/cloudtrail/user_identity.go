package cloudtrail

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
)

// callerParts splits the resource of a caller ARN: the kind ("user",
// "assumed-role", "federated-user" or "root"), the name, and the role of an
// assumed-role session. The path of a user is left out.
func callerParts(arn string) (kind, name, role string) {
	resource := arn[strings.LastIndex(arn, ":")+1:]

	kind, rest, _ := strings.Cut(resource, "/")
	name = rest[strings.LastIndex(rest, "/")+1:]

	if kind == "assumed-role" {
		role, name, _ = strings.Cut(rest, "/")
	}

	return kind, name, role
}

// callerName is the Username of an event: the name of the user, or of the
// session of a role.
func callerName(arn string) string {
	kind, name, _ := callerParts(arn)
	if kind == "root" {
		return kind
	}

	return name
}

// userIdentity is the userIdentity element of an event record, in the shape
// CloudTrail has for the kind of caller.
func (m *Mock) userIdentity(e *driver.Event) map[string]any {
	id := map[string]any{
		"type":        "IAMUser",
		"accountId":   m.opts.AccountID,
		"accessKeyId": e.AccessKeyID,
	}

	if e.CallerARN != "" {
		id["arn"], id["principalId"] = e.CallerARN, e.CallerID
	}

	switch kind, _, role := callerParts(e.CallerARN); kind {
	case "assumed-role":
		roleID, _, _ := strings.Cut(e.CallerID, ":")
		id["type"] = "AssumedRole"
		id["sessionContext"] = map[string]any{"sessionIssuer": map[string]any{
			"type":        "Role",
			"principalId": roleID,
			"arn":         "arn:aws:iam::" + m.opts.AccountID + ":role/" + role,
			"accountId":   m.opts.AccountID,
			"userName":    role,
		}}
	case "federated-user":
		id["type"] = "FederatedUser"
	case "root":
		id["type"] = "Root"
	default:
		id["userName"] = e.Username
	}

	return id
}
