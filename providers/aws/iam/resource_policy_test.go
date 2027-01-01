package iam

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
)

func TestEvaluateServicePolicy(t *testing.T) {
	const q = "arn:aws:sqs:us-east-1:1:q"

	m := New(config.NewOptions())
	svc := `"Principal":{"Service":"sns.amazonaws.com"}`
	cond := `"Condition":{"ArnLike":{"aws:SourceArn":"arn:aws:sns:*:1:t*"}}`

	tests := []struct {
		name        string
		doc         string
		src         string
		allow, deny bool
	}{
		{"allow", `{"Statement":[{"Effect":"Allow",` + svc + `,"Action":"sqs:SendMessage","Resource":"` + q + `"}]}`, "", true, false},
		{"condition match", `{"Statement":[{"Effect":"Allow",` + svc + `,"Action":"sqs:*","Resource":"` + q + `",` + cond + `}]}`, "arn:aws:sns:us-east-1:1:t1", true, false},
		{"condition miss", `{"Statement":[{"Effect":"Allow",` + svc + `,"Action":"sqs:*","Resource":"` + q + `",` + cond + `}]}`, "arn:aws:sns:us-east-1:1:x", false, false},
		{"other service", `{"Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sqs:*","Resource":"*"}]}`, "", false, false},
		{"account principal", `{"Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::1:root"},"Action":"sqs:*","Resource":"*"}]}`, "", false, false},
		{"star", `{"Statement":[{"Effect":"Allow","Principal":"*","Action":"sqs:SendMessage","Resource":"*"}]}`, "", true, false},
		{"deny", `{"Statement":[{"Effect":"Deny","Principal":"*","Action":"sqs:*","Resource":"*"}]}`, "", false, true},
		{"wrong action", `{"Statement":[{"Effect":"Allow",` + svc + `,"Action":"sqs:ReceiveMessage","Resource":"*"}]}`, "", false, false},
		{"malformed", `{`, "", false, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			allow, deny := m.EvaluateServicePolicy(context.Background(), tc.doc, "sns.amazonaws.com", "sqs:SendMessage", q,
				map[string]string{"aws:SourceArn": tc.src})
			if allow != tc.allow || deny != tc.deny {
				t.Fatalf("got allow=%v deny=%v, want %v %v", allow, deny, tc.allow, tc.deny)
			}
		})
	}
}
