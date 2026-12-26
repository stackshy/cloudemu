package errors

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCode_String(t *testing.T) {
	tests := []struct {
		name   string
		code   Code
		expect string
	}{
		{name: "OK", code: OK, expect: "OK"},
		{name: "NotFound", code: NotFound, expect: "NotFound"},
		{name: "AlreadyExists", code: AlreadyExists, expect: "AlreadyExists"},
		{name: "InvalidArgument", code: InvalidArgument, expect: "InvalidArgument"},
		{name: "FailedPrecondition", code: FailedPrecondition, expect: "FailedPrecondition"},
		{name: "PermissionDenied", code: PermissionDenied, expect: "PermissionDenied"},
		{name: "Throttled", code: Throttled, expect: "Throttled"},
		{name: "Internal", code: Internal, expect: "Internal"},
		{name: "Unimplemented", code: Unimplemented, expect: "Unimplemented"},
		{name: "ResourceExhausted", code: ResourceExhausted, expect: "ResourceExhausted"},
		{name: "Unavailable", code: Unavailable, expect: "Unavailable"},
		{name: "Unauthenticated", code: Unauthenticated, expect: "Unauthenticated"},
		{name: "Aborted", code: Aborted, expect: "Aborted"},
		{name: "unknown code", code: Code(999), expect: "Code(999)"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expect, tc.code.String())
		})
	}
}

func TestNew(t *testing.T) {
	tests := []struct {
		name    string
		code    Code
		msg     string
		wantErr string
	}{
		{name: "not found", code: NotFound, msg: "bucket missing", wantErr: "NotFound: bucket missing"},
		{name: "already exists", code: AlreadyExists, msg: "duplicate", wantErr: "AlreadyExists: duplicate"},
		{name: "empty message", code: Internal, msg: "", wantErr: "Internal: "},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := New(tc.code, tc.msg)
			assert.Equal(t, tc.code, err.Code)
			assert.Equal(t, tc.msg, err.Message)
			assert.Equal(t, tc.wantErr, err.Error())
		})
	}
}

func TestNewf(t *testing.T) {
	tests := []struct {
		name    string
		code    Code
		format  string
		args    []any
		wantMsg string
	}{
		{name: "formatted message", code: NotFound, format: "resource %s not found", args: []any{"vm-1"}, wantMsg: "resource vm-1 not found"},
		{name: "no args", code: InvalidArgument, format: "bad input", args: nil, wantMsg: "bad input"},
		{name: "numeric arg", code: Throttled, format: "limit %d exceeded", args: []any{100}, wantMsg: "limit 100 exceeded"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Newf(tc.code, tc.format, tc.args...)
			assert.Equal(t, tc.code, err.Code)
			assert.Equal(t, tc.wantMsg, err.Message)
		})
	}
}

func TestGetCode(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		expect Code
	}{
		{name: "nil error", err: nil, expect: OK},
		{name: "cloudemu error", err: New(NotFound, "gone"), expect: NotFound},
		{name: "standard error", err: fmt.Errorf("oops"), expect: Internal},
		{name: "wrapped cloudemu error", err: fmt.Errorf("wrap: %w", New(AlreadyExists, "dup")), expect: AlreadyExists},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expect, GetCode(tc.err))
		})
	}
}

func TestIsNotFound(t *testing.T) {
	assert.True(t, IsNotFound(New(NotFound, "x")))
	assert.False(t, IsNotFound(New(Internal, "x")))
	assert.False(t, IsNotFound(nil))
}

func TestIsAlreadyExists(t *testing.T) {
	assert.True(t, IsAlreadyExists(New(AlreadyExists, "x")))
	assert.False(t, IsAlreadyExists(New(NotFound, "x")))
	assert.False(t, IsAlreadyExists(nil))
}

func TestIsThrottled(t *testing.T) {
	assert.True(t, IsThrottled(New(Throttled, "x")))
	assert.False(t, IsThrottled(New(OK, "x")))
	assert.False(t, IsThrottled(nil))
}

func TestIsInvalidArgument(t *testing.T) {
	assert.True(t, IsInvalidArgument(New(InvalidArgument, "x")))
	assert.False(t, IsInvalidArgument(New(NotFound, "x")))
	assert.False(t, IsInvalidArgument(nil))
}

func TestIsFailedPrecondition(t *testing.T) {
	assert.True(t, IsFailedPrecondition(New(FailedPrecondition, "x")))
	assert.False(t, IsFailedPrecondition(New(OK, "x")))
	assert.False(t, IsFailedPrecondition(nil))
}

func TestIsPermissionDenied(t *testing.T) {
	assert.True(t, IsPermissionDenied(New(PermissionDenied, "x")))
	assert.False(t, IsPermissionDenied(New(NotFound, "x")))
	assert.False(t, IsPermissionDenied(nil))
}

func TestError_ImplementsErrorInterface(t *testing.T) {
	var err error = New(NotFound, "test")
	assert.NotNil(t, err)
	assert.Contains(t, err.Error(), "NotFound")
}

func TestReasonOf(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		expect string
	}{
		{name: "nil error", err: nil, expect: ""},
		{name: "standard error", err: fmt.Errorf("oops"), expect: ""},
		{name: "no reason", err: New(NotFound, "gone"), expect: ""},
		{name: "reason", err: NewReason(Aborted, "LeaseIdMismatchWithLeaseOperation", "lease id mismatch"),
			expect: "LeaseIdMismatchWithLeaseOperation"},
		{name: "formatted reason", err: NewReasonf(Throttled, "RequestThrottled", "rate %d exceeded", 5),
			expect: "RequestThrottled"},
		{name: "wrapped reason", err: fmt.Errorf("wrap: %w", NewReason(NotFound, "NoSuchBucket", "missing")),
			expect: "NoSuchBucket"},
		{name: "joined reason", err: errors.Join(fmt.Errorf("first"), NewReason(Unauthenticated, "ExpiredToken", "expired")),
			expect: "ExpiredToken"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expect, ReasonOf(tc.err))
		})
	}
}

type testCancellation struct {
	Reasons []string
}

func TestDetailOf(t *testing.T) {
	want := testCancellation{Reasons: []string{"ConditionalCheckFailed", "None"}}
	base := NewReason(InvalidArgument, "TransactionCanceledException", "canceled")

	tests := []struct {
		name   string
		err    error
		want   testCancellation
		wantOK bool
	}{
		{name: "nil error", err: nil},
		{name: "standard error", err: fmt.Errorf("oops")},
		{name: "no details", err: base},
		{name: "other detail type", err: base.WithDetails("text")},
		{name: "pointer is not the value type", err: base.WithDetails(&want)},
		{name: "details", err: base.WithDetails(want), want: want, wantOK: true},
		{name: "wrapped details", err: fmt.Errorf("wrap: %w", base.WithDetails(want)), want: want, wantOK: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DetailOf[testCancellation](tc.err)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("copy leaves the original unchanged", func(t *testing.T) {
		withDetails := base.WithDetails(want)
		assert.Nil(t, base.Details)
		assert.Equal(t, base.Code, withDetails.Code)
		assert.Equal(t, base.Reason, withDetails.Reason)
		assert.Equal(t, base.Message, withDetails.Message)
	})
}

func TestCodes(t *testing.T) {
	codes := Codes()

	assert.Equal(t, []Code{
		NotFound, AlreadyExists, InvalidArgument, FailedPrecondition, PermissionDenied, Throttled,
		Internal, Unimplemented, ResourceExhausted, Unavailable, Unauthenticated, Aborted,
	}, codes)
	assert.Len(t, codes, len(codeNames())-1, "every named code except OK")

	for _, c := range codes {
		t.Run(c.String(), func(t *testing.T) {
			assert.NotEqual(t, OK, c)
			assert.NotEqual(t, fmt.Sprintf("Code(%d)", int(c)), c.String(), "code has no name")
		})
	}
}

func TestParseCode(t *testing.T) {
	for _, c := range Codes() {
		got, ok := ParseCode(c.String())
		assert.True(t, ok, c.String())
		assert.Equal(t, c, got)
	}

	for _, name := range []string{"", "OK", "throttled", "Frob", "Code(6)"} {
		_, ok := ParseCode(name)
		assert.False(t, ok, name)
	}
}

func TestMessageWithReason(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantMsg   string
		wantError string
	}{
		{name: "reason stays out of the message", err: NewReason(Aborted, "PreconditionFailed", "etag mismatch"),
			wantMsg: "etag mismatch", wantError: "Aborted: etag mismatch"},
		{name: "formatted", err: NewReasonf(Unauthenticated, "InvalidClientTokenId", "key %s unknown", "AKIA1"),
			wantMsg: "key AKIA1 unknown", wantError: "Unauthenticated: key AKIA1 unknown"},
		{name: "details stay out of the message", err: NewReason(NotFound, "NoSuchKey", "missing").WithDetails(testCancellation{}),
			wantMsg: "missing", wantError: "NotFound: missing"},
		{name: "wrapped", err: fmt.Errorf("ctx: %w", NewReason(Throttled, "RequestThrottled", "slow down")),
			wantMsg: "slow down", wantError: "ctx: Throttled: slow down"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantMsg, Message(tc.err))
			assert.Equal(t, tc.wantError, tc.err.Error())
		})
	}
}

func TestIsMatchesTheReason(t *testing.T) {
	sentinel := NewReason(NotFound, "NoSuchBucket", "missing")

	assert.ErrorIs(t, sentinel.WithDetails(1), sentinel)
	assert.ErrorIs(t, fmt.Errorf("wrap: %w", sentinel.WithDetails(1)), sentinel)
	assert.NotErrorIs(t, NewReason(NotFound, "NoSuchKey", "missing"), sentinel)
	assert.NotErrorIs(t, NewReason(FailedPrecondition, "NoSuchBucket", "missing"), sentinel)
	assert.NotErrorIs(t, New(NotFound, "missing"), New(NotFound, "missing"), "errors without a reason stay distinct")
	assert.NotErrorIs(t, sentinel, fmt.Errorf("oops"))
}

func TestWithDetail(t *testing.T) {
	got := WithDetail(fmt.Errorf("wrap: %w", NewReason(NotFound, "NoSuchKey", "missing")), 7)
	assert.Equal(t, &Error{Code: NotFound, Reason: "NoSuchKey", Message: "missing", Details: 7}, got)
	assert.Equal(t, &Error{Code: Internal, Message: "oops", Details: 7}, WithDetail(fmt.Errorf("oops"), 7))
}
