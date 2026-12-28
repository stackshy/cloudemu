package cloudtrail

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
)

// TestEventNamesItsCaller: an event says who made the call, in the shape
// CloudTrail has for a user, a role session, a federated user and the root.
func TestEventNamesItsCaller(t *testing.T) {
	const account = "123456789012"

	for _, tc := range []struct{ arn, id, wantType, wantUser, wantIssuer string }{
		{"arn:aws:iam::" + account + ":user/team/alice", "AIDAALICE", "IAMUser", "alice", ""},
		{"arn:aws:sts::" + account + ":assumed-role/deploy/ci", "AROADEPLOY:ci", "AssumedRole", "ci", "AROADEPLOY"},
		{"arn:aws:sts::" + account + ":federated-user/bob", account + ":bob", "FederatedUser", "bob", ""},
		{"arn:aws:iam::" + account + ":root", account, "Root", "root", ""},
	} {
		m := New(config.NewOptions(config.WithAccountID(account)))
		m.RecordEvent(&driver.Event{EventName: "CreateVpc", CallerARN: tc.arn, CallerID: tc.id})

		got, _, err := m.LookupEvents(t.Context(), driver.LookupInput{
			LookupAttributes: []driver.LookupAttribute{{AttributeKey: "Username", AttributeValue: tc.wantUser}},
		})
		require.NoError(t, err)
		require.Len(t, got, 1, tc.arn)

		var record struct {
			UserIdentity struct {
				Type, ARN, PrincipalID string
				SessionContext         struct {
					SessionIssuer struct{ PrincipalID, ARN string }
				}
			}
		}

		require.NoError(t, json.Unmarshal([]byte(got[0].CloudTrailEvent), &record))

		id := record.UserIdentity
		assert.Equal(t, []string{tc.wantType, tc.arn, tc.id}, []string{id.Type, id.ARN, id.PrincipalID})
		assert.Equal(t, tc.wantIssuer, id.SessionContext.SessionIssuer.PrincipalID)
	}
}
