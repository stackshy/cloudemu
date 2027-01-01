package servicebus

import "testing"

func TestAccountNameDefault(t *testing.T) {
	m, _ := newTestMock()

	if m.AccountName("") != "cloudemu" || m.AccountName("acct") != "acct" {
		t.Error("AccountName does not default to cloudemu")
	}
}
