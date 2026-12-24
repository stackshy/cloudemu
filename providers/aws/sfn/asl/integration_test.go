package asl

import "testing"

func TestParseTarget(t *testing.T) {
	cases := []struct {
		res     string
		ok      bool
		kind    taskKind
		pattern integrationPattern
		service string
		action  string
		sdk     bool
	}{
		{"arn:aws:lambda:us-east-1:1:function:f", true, kindLambdaARN, patternRequestResponse, "", "", false},
		{"arn:aws:states:::lambda:invoke", true, kindLambdaInvoke, patternRequestResponse, "lambda", "invoke", false},
		{"arn:aws:states:::lambda:invoke.waitForTaskToken", true, kindLambdaInvoke, patternWaitToken, "lambda", "invoke", false},
		{"arn:aws:states:::sqs:sendMessage", true, kindService, patternRequestResponse, "sqs", "sendMessage", false},
		{"arn:aws:states:::sqs:sendMessage.waitForTaskToken", true, kindService, patternWaitToken, "sqs", "sendMessage", false},
		{"arn:aws:states:::sns:publish", true, kindService, patternRequestResponse, "sns", "publish", false},
		{"arn:aws:states:::dynamodb:updateItem", true, kindService, patternRequestResponse, "dynamodb", "updateItem", false},
		{"arn:aws:states:::states:startExecution.sync:2", true, kindService, patternSync2, "states", "startExecution", false},
		{"arn:aws:states:::states:startExecution.sync", true, kindService, patternSync, "states", "startExecution", false},
		{"arn:aws:states:::aws-sdk:sqs:sendMessage", true, kindService, patternRequestResponse, "sqs", "sendMessage", true},
		{"arn:aws:states:us-east-1:1:activity:work", true, kindActivity, patternWaitToken, "", "", false},
		{"arn:aws:states:::ecs:runTask", false, 0, 0, "", "", false},
		{"arn:aws:states:::dynamodb:getItem.sync", false, 0, 0, "", "", false},
		{"arn:aws:states:::lambda:invoke.sync", false, 0, 0, "", "", false},
		{"not-an-arn", false, 0, 0, "", "", false},
	}

	for _, tc := range cases {
		got, ok := parseTarget(tc.res)
		if ok != tc.ok {
			t.Errorf("%s: ok=%v want %v", tc.res, ok, tc.ok)
			continue
		}

		if ok && (got.kind != tc.kind || got.pattern != tc.pattern || got.service != tc.service ||
			got.action != tc.action || got.sdk != tc.sdk) {
			t.Errorf("%s: got %+v", tc.res, got)
		}
	}
}

func TestNeedsBackground(t *testing.T) {
	cases := map[string]bool{
		`{"StartAt":"A","States":{"A":{"Type":"Pass","End":true}}}`:                                                                false,
		`{"StartAt":"A","States":{"A":{"Type":"Task","Resource":"arn:aws:states:::sqs:sendMessage","End":true}}}`:                  false,
		`{"StartAt":"A","States":{"A":{"Type":"Task","Resource":"arn:aws:states:::sqs:sendMessage.waitForTaskToken","End":true}}}`: true,
		`{"StartAt":"A","States":{"A":{"Type":"Task","Resource":"arn:aws:states:::states:startExecution.sync","End":true}}}`:       true,
		`{"StartAt":"A","States":{"A":{"Type":"Parallel","End":true,"Branches":[{"StartAt":"B","States":{"B":{"Type":"Task",` +
			`"Resource":"arn:aws:states:us-east-1:1:activity:w","End":true}}}]}}}`: true,
	}

	for def, want := range cases {
		parsed, err := Parse(def)
		if err != nil {
			t.Fatalf("Parse(%s): %v", def, err)
		}

		if got := NeedsBackground(parsed); got != want {
			t.Errorf("NeedsBackground(%s) = %v, want %v", def, got, want)
		}
	}
}
