package aws

import (
	"context"
	"regexp"
	"testing"

	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

// A role with no RoleName gets a CloudFormation-generated name. With a long
// stack name and logical ID that name must still fit IAM's 64-character limit,
// or IAM refuses the role and the stack rolls back.
func TestCFNGeneratedRoleNameFitsIAMLimit(t *testing.T) {
	const (
		stackName = "orders-service-production-eu-west-1-blue"
		logicalID = "OrdersWorkerTaskRole"
	)

	if n := len(stackName) + len(logicalID) + len("--") + 12; n <= 64 {
		t.Fatalf("the unshortened name has %d characters, want more than 64", n)
	}

	ctx := context.Background()
	p := New()
	body := `{"Resources":{"` + logicalID + `":{"Type":"AWS::IAM::Role","Properties":{
		"AssumeRolePolicyDocument":{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
			"Principal":{"Service":"ec2.amazonaws.com"},"Action":"sts:AssumeRole"}]}}}}}`

	st, err := p.CloudFormation.CreateStack(ctx, &cfn.CreateStackInput{
		StackName: stackName, TemplateBody: body, Capabilities: []string{cfn.CapabilityNamedIAM},
	})
	if err != nil {
		t.Fatalf("CreateStack: %v", err)
	}

	if st.Status != cfn.StatusCreateComplete {
		t.Fatalf("stack status %s (%s), want CREATE_COMPLETE", st.Status, st.StatusReason)
	}

	res, err := p.CloudFormation.DescribeStackResources(ctx, stackName)
	if err != nil || len(res) != 1 {
		t.Fatalf("DescribeStackResources: %+v %v, want one resource", res, err)
	}

	name := res[0].PhysicalID
	if len(name) > 64 {
		t.Fatalf("generated name %q is %d characters, want at most 64", name, len(name))
	}

	if !regexp.MustCompile(`^orders-service-.*-Orders.*-[0-9a-f]{12}$`).MatchString(name) {
		t.Fatalf("generated name %q, want {stack}-{logicalId}-{12 chars}", name)
	}

	if _, err := p.IAM.GetRole(ctx, name); err != nil {
		t.Fatalf("GetRole(%q): %v", name, err)
	}
}
