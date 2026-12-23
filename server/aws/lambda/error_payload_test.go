package lambda

import (
	"testing"

	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

func TestLambdaError(t *testing.T) {
	tests := []struct {
		name     string
		out      sdrv.InvokeOutput
		wantType string
		wantMsg  string
	}{
		{
			name:     "engine reports the exception type",
			out:      sdrv.InvokeOutput{Error: "ValueError: boom", ErrorType: "ValueError"},
			wantType: "ValueError",
			wantMsg:  "boom",
		},
		{
			name:     "no type falls back to HandlerError",
			out:      sdrv.InvokeOutput{Error: "something failed"},
			wantType: "HandlerError",
			wantMsg:  "something failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotType, gotMsg := lambdaError(&tt.out)
			if gotType != tt.wantType || gotMsg != tt.wantMsg {
				t.Fatalf("lambdaError() = (%q, %q), want (%q, %q)", gotType, gotMsg, tt.wantType, tt.wantMsg)
			}
		})
	}
}
