package librarytest

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func TestIAMPolicyVersions(t *testing.T) {
	ctx := context.Background()

	providers := []struct {
		name string
		iam  iamdriver.IAM
	}{
		{"aws", cloudemu.NewAWS().IAM},
		{"azure", cloudemu.NewAzure().IAM},
		{"gcp", cloudemu.NewGCP().IAM},
	}

	for _, tc := range providers {
		t.Run(tc.name, func(t *testing.T) {
			p, err := tc.iam.CreatePolicy(ctx, iamdriver.PolicyConfig{Name: "vpol", PolicyDocument: `{"v":1}`})
			if err != nil {
				t.Fatal(err)
			}

			// CreatePolicy auto-seeds a default v1.
			versions, err := tc.iam.ListPolicyVersions(ctx, p.ARN)
			if err != nil {
				t.Fatal(err)
			}
			if len(versions) != 1 || versions[0].VersionID != "v1" || !versions[0].IsDefaultVersion {
				t.Fatalf("expected seeded default v1, got %+v", versions)
			}

			// A new default version updates the policy's effective document.
			v2, err := tc.iam.CreatePolicyVersion(ctx, iamdriver.PolicyVersionConfig{
				PolicyARN: p.ARN, PolicyDocument: `{"v":2}`, SetAsDefault: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !v2.IsDefaultVersion {
				t.Error("expected v2 to be the default version")
			}

			got, err := tc.iam.GetPolicy(ctx, p.ARN)
			if err != nil {
				t.Fatal(err)
			}
			if got.PolicyDocument != `{"v":2}` {
				t.Errorf("expected effective document to follow default, got %q", got.PolicyDocument)
			}

			// The default version cannot be deleted; a non-default one can.
			if err := tc.iam.DeletePolicyVersion(ctx, p.ARN, "v2"); err == nil {
				t.Error("expected error deleting the default version")
			}
			if err := tc.iam.DeletePolicyVersion(ctx, p.ARN, "v1"); err != nil {
				t.Fatalf("unexpected error deleting non-default version: %v", err)
			}
		})
	}
}

func TestIAMCheckPermission(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	// Create user
	_, err := p.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}

	// No policies attached, should deny
	allowed, err := p.IAM.CheckPermission(ctx, "alice", "s3:GetObject", "arn:aws:s3:::my-bucket/*")
	if err != nil {
		t.Fatal(err)
	}
	if allowed {
		t.Error("expected deny with no policies attached")
	}

	// Create Allow policy for s3:*
	allowPolicy, err := p.IAM.CreatePolicy(ctx, iamdriver.PolicyConfig{
		Name: "s3-allow",
		PolicyDocument: `{
			"Version": "2012-10-17",
			"Statement": [
				{"Effect": "Allow", "Action": "s3:*", "Resource": "*"}
			]
		}`,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Attach and check
	if err := p.IAM.AttachUserPolicy(ctx, "alice", allowPolicy.ARN); err != nil {
		t.Fatal(err)
	}

	allowed, err = p.IAM.CheckPermission(ctx, "alice", "s3:GetObject", "arn:aws:s3:::my-bucket/key")
	if err != nil {
		t.Fatal(err)
	}
	if !allowed {
		t.Error("expected allow with s3:* policy")
	}

	// Non-matching action should deny
	allowed, err = p.IAM.CheckPermission(ctx, "alice", "ec2:DescribeInstances", "arn:aws:ec2:::*")
	if err != nil {
		t.Fatal(err)
	}
	if allowed {
		t.Error("expected deny for ec2 action with only s3 policy")
	}

	// Create explicit Deny policy for s3:DeleteObject
	denyPolicy, err := p.IAM.CreatePolicy(ctx, iamdriver.PolicyConfig{
		Name: "s3-deny-delete",
		PolicyDocument: `{
			"Version": "2012-10-17",
			"Statement": [
				{"Effect": "Deny", "Action": "s3:DeleteObject", "Resource": "*"}
			]
		}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.IAM.AttachUserPolicy(ctx, "alice", denyPolicy.ARN); err != nil {
		t.Fatal(err)
	}

	// Explicit Deny should win even though Allow s3:* is also attached
	allowed, err = p.IAM.CheckPermission(ctx, "alice", "s3:DeleteObject", "arn:aws:s3:::my-bucket/key")
	if err != nil {
		t.Fatal(err)
	}
	if allowed {
		t.Error("expected deny: explicit Deny should override Allow")
	}
}

func TestIAMGroupsAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	// Create user and group
	_, err := p.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}

	grp, err := p.IAM.CreateGroup(ctx, iamdriver.GroupConfig{
		Name: "developers",
		Path: "/eng/",
	})
	if err != nil {
		t.Fatal(err)
	}

	if grp.Name != "developers" {
		t.Errorf("expected group name developers, got %s", grp.Name)
	}

	if grp.ARN == "" {
		t.Error("expected non-empty ARN")
	}

	// Duplicate group should fail
	_, err = p.IAM.CreateGroup(ctx, iamdriver.GroupConfig{
		Name: "developers",
	})
	if err == nil {
		t.Error("expected error for duplicate group")
	}

	// Get group
	got, err := p.IAM.GetGroup(ctx, "developers")
	if err != nil {
		t.Fatal(err)
	}

	if got.Path != "/eng/" {
		t.Errorf("expected path /eng/, got %s", got.Path)
	}

	// List groups
	groups, err := p.IAM.ListGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if len(groups) != 1 {
		t.Errorf("expected 1 group, got %d", len(groups))
	}

	// Add user to group
	if err := p.IAM.AddUserToGroup(ctx, "alice", "developers"); err != nil {
		t.Fatal(err)
	}

	// List groups for user
	userGroups, err := p.IAM.ListGroupsForUser(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	if len(userGroups) != 1 {
		t.Errorf("expected 1 group for user, got %d", len(userGroups))
	}

	// Remove user from group
	if err := p.IAM.RemoveUserFromGroup(ctx, "alice", "developers"); err != nil {
		t.Fatal(err)
	}

	userGroups, err = p.IAM.ListGroupsForUser(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	if len(userGroups) != 0 {
		t.Errorf("expected 0 groups after removal, got %d", len(userGroups))
	}

	// Delete group
	if err := p.IAM.DeleteGroup(ctx, "developers"); err != nil {
		t.Fatal(err)
	}

	_, err = p.IAM.GetGroup(ctx, "developers")
	if err == nil {
		t.Error("expected error after deleting group")
	}
}

func TestIAMGroupsAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	_, err := p.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "bob"})
	if err != nil {
		t.Fatal(err)
	}

	grp, err := p.IAM.CreateGroup(ctx, iamdriver.GroupConfig{
		Name: "admins",
	})
	if err != nil {
		t.Fatal(err)
	}

	if grp.Name != "admins" {
		t.Errorf("expected group name admins, got %s", grp.Name)
	}

	if err := p.IAM.AddUserToGroup(ctx, "bob", "admins"); err != nil {
		t.Fatal(err)
	}

	userGroups, err := p.IAM.ListGroupsForUser(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}

	if len(userGroups) != 1 {
		t.Errorf("expected 1 group, got %d", len(userGroups))
	}

	if err := p.IAM.RemoveUserFromGroup(ctx, "bob", "admins"); err != nil {
		t.Fatal(err)
	}

	if err := p.IAM.DeleteGroup(ctx, "admins"); err != nil {
		t.Fatal(err)
	}
}

func TestIAMGroupsGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	_, err := p.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "carol"})
	if err != nil {
		t.Fatal(err)
	}

	grp, err := p.IAM.CreateGroup(ctx, iamdriver.GroupConfig{
		Name: "viewers",
	})
	if err != nil {
		t.Fatal(err)
	}

	if grp.Name != "viewers" {
		t.Errorf("expected group name viewers, got %s", grp.Name)
	}

	if err := p.IAM.AddUserToGroup(ctx, "carol", "viewers"); err != nil {
		t.Fatal(err)
	}

	userGroups, err := p.IAM.ListGroupsForUser(ctx, "carol")
	if err != nil {
		t.Fatal(err)
	}

	if len(userGroups) != 1 {
		t.Errorf("expected 1 group, got %d", len(userGroups))
	}

	if err := p.IAM.RemoveUserFromGroup(ctx, "carol", "viewers"); err != nil {
		t.Fatal(err)
	}

	if err := p.IAM.DeleteGroup(ctx, "viewers"); err != nil {
		t.Fatal(err)
	}
}

func TestAccessKeysAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	_, err := p.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "dave"})
	if err != nil {
		t.Fatal(err)
	}

	// Create access key
	ak, err := p.IAM.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{
		UserName: "dave",
	})
	if err != nil {
		t.Fatal(err)
	}

	if ak.AccessKeyID == "" {
		t.Error("expected non-empty access key ID")
	}

	if ak.SecretAccessKey == "" {
		t.Error("expected non-empty secret access key")
	}

	if ak.UserName != "dave" {
		t.Errorf("expected user dave, got %s", ak.UserName)
	}

	if ak.Status != "Active" {
		t.Errorf("expected Active status, got %s", ak.Status)
	}

	// List access keys
	keys, err := p.IAM.ListAccessKeys(ctx, "dave")
	if err != nil {
		t.Fatal(err)
	}

	if len(keys) != 1 {
		t.Errorf("expected 1 key, got %d", len(keys))
	}

	// Create another key
	ak2, err := p.IAM.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{
		UserName: "dave",
	})
	if err != nil {
		t.Fatal(err)
	}

	keys, err = p.IAM.ListAccessKeys(ctx, "dave")
	if err != nil {
		t.Fatal(err)
	}

	if len(keys) != 2 {
		t.Errorf("expected 2 keys, got %d", len(keys))
	}

	// Delete access key
	if err := p.IAM.DeleteAccessKey(ctx, "dave", ak.AccessKeyID); err != nil {
		t.Fatal(err)
	}

	keys, err = p.IAM.ListAccessKeys(ctx, "dave")
	if err != nil {
		t.Fatal(err)
	}

	if len(keys) != 1 {
		t.Errorf("expected 1 key after delete, got %d", len(keys))
	}

	// Delete wrong user should fail
	err = p.IAM.DeleteAccessKey(ctx, "nobody", ak2.AccessKeyID)
	if err == nil {
		t.Error("expected error deleting key with wrong user")
	}

	// Create key for nonexistent user should fail
	_, err = p.IAM.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{
		UserName: "nonexistent",
	})
	if err == nil {
		t.Error("expected error creating key for nonexistent user")
	}
}

func testInstanceProfileOps(
	t *testing.T,
	iamSvc iamdriver.IAM,
	providerName string,
) {
	t.Helper()

	ctx := context.Background()

	// Create instance profile
	profile, err := iamSvc.CreateInstanceProfile(ctx, iamdriver.InstanceProfileConfig{
		Name: "web-server-profile",
		Tags: map[string]string{"env": "test"},
	})
	if err != nil {
		t.Fatalf("[%s] CreateInstanceProfile: %v", providerName, err)
	}

	if profile.Name != "web-server-profile" {
		t.Errorf("[%s] expected name web-server-profile, got %s", providerName, profile.Name)
	}

	if profile.ARN == "" {
		t.Errorf("[%s] expected non-empty ARN", providerName)
	}

	if profile.ID == "" {
		t.Errorf("[%s] expected non-empty ID", providerName)
	}

	if profile.CreatedAt == "" {
		t.Errorf("[%s] expected non-empty CreatedAt", providerName)
	}

	// Duplicate should fail
	_, err = iamSvc.CreateInstanceProfile(ctx, iamdriver.InstanceProfileConfig{
		Name: "web-server-profile",
	})
	if err == nil {
		t.Errorf("[%s] expected error for duplicate instance profile", providerName)
	}

	// Empty name should fail
	_, err = iamSvc.CreateInstanceProfile(ctx, iamdriver.InstanceProfileConfig{})
	if err == nil {
		t.Errorf("[%s] expected error for empty name", providerName)
	}

	// Get instance profile
	got, err := iamSvc.GetInstanceProfile(ctx, "web-server-profile")
	if err != nil {
		t.Fatalf("[%s] GetInstanceProfile: %v", providerName, err)
	}

	if got.Name != "web-server-profile" {
		t.Errorf("[%s] expected name web-server-profile, got %s", providerName, got.Name)
	}

	// Get non-existent should fail
	_, err = iamSvc.GetInstanceProfile(ctx, "nonexistent")
	if err == nil {
		t.Errorf("[%s] expected error for nonexistent profile", providerName)
	}

	// Create a role to associate
	_, err = iamSvc.CreateRole(ctx, iamdriver.RoleConfig{Name: "ec2-role"})
	if err != nil {
		t.Fatalf("[%s] CreateRole: %v", providerName, err)
	}

	// Add role to instance profile
	if err := iamSvc.AddRoleToInstanceProfile(ctx, "web-server-profile", "ec2-role"); err != nil {
		t.Fatalf("[%s] AddRoleToInstanceProfile: %v", providerName, err)
	}

	// Verify role is set
	got, err = iamSvc.GetInstanceProfile(ctx, "web-server-profile")
	if err != nil {
		t.Fatalf("[%s] GetInstanceProfile after add role: %v", providerName, err)
	}

	if got.RoleName != "ec2-role" {
		t.Errorf("[%s] expected role ec2-role, got %s", providerName, got.RoleName)
	}

	// Add role to nonexistent profile should fail
	if err := iamSvc.AddRoleToInstanceProfile(ctx, "nonexistent", "ec2-role"); err == nil {
		t.Errorf("[%s] expected error adding role to nonexistent profile", providerName)
	}

	// Add nonexistent role should fail
	if err := iamSvc.AddRoleToInstanceProfile(ctx, "web-server-profile", "nonexistent"); err == nil {
		t.Errorf("[%s] expected error adding nonexistent role", providerName)
	}

	// List instance profiles
	profiles, err := iamSvc.ListInstanceProfiles(ctx)
	if err != nil {
		t.Fatalf("[%s] ListInstanceProfiles: %v", providerName, err)
	}

	if len(profiles) != 1 {
		t.Errorf("[%s] expected 1 profile, got %d", providerName, len(profiles))
	}

	// Remove role from instance profile
	if err := iamSvc.RemoveRoleFromInstanceProfile(ctx, "web-server-profile", "ec2-role"); err != nil {
		t.Fatalf("[%s] RemoveRoleFromInstanceProfile: %v", providerName, err)
	}

	// Verify role is cleared
	got, err = iamSvc.GetInstanceProfile(ctx, "web-server-profile")
	if err != nil {
		t.Fatalf("[%s] GetInstanceProfile after remove role: %v", providerName, err)
	}

	if got.RoleName != "" {
		t.Errorf("[%s] expected empty role, got %s", providerName, got.RoleName)
	}

	// Remove role from nonexistent profile should fail
	if err := iamSvc.RemoveRoleFromInstanceProfile(ctx, "nonexistent", "ec2-role"); err == nil {
		t.Errorf("[%s] expected error removing role from nonexistent profile", providerName)
	}

	// Remove wrong role should fail
	if err := iamSvc.RemoveRoleFromInstanceProfile(ctx, "web-server-profile", "wrong-role"); err == nil {
		t.Errorf("[%s] expected error removing wrong role", providerName)
	}

	// Delete instance profile
	if err := iamSvc.DeleteInstanceProfile(ctx, "web-server-profile"); err != nil {
		t.Fatalf("[%s] DeleteInstanceProfile: %v", providerName, err)
	}

	// Delete nonexistent should fail
	if err := iamSvc.DeleteInstanceProfile(ctx, "web-server-profile"); err == nil {
		t.Errorf("[%s] expected error deleting nonexistent profile", providerName)
	}

	// Verify deleted
	_, err = iamSvc.GetInstanceProfile(ctx, "web-server-profile")
	if err == nil {
		t.Errorf("[%s] expected error after deleting profile", providerName)
	}
}

func TestInstanceProfileAWS(t *testing.T) {
	p := cloudemu.NewAWS()
	testInstanceProfileOps(t, p.IAM, "AWS")
}

func TestInstanceProfileAzure(t *testing.T) {
	p := cloudemu.NewAzure()
	testInstanceProfileOps(t, p.IAM, "Azure")
}

func TestInstanceProfileGCP(t *testing.T) {
	p := cloudemu.NewGCP()
	testInstanceProfileOps(t, p.IAM, "GCP")
}
