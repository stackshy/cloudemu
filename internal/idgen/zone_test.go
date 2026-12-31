package idgen

import "testing"

func TestAWSZoneID(t *testing.T) {
	for zone, want := range map[string]string{
		"us-east-1a": "us-east-1-az1",
		"eu-west-1c": "eu-west-1-az3",
		"us-east-1":  "",
		"":           "",
	} {
		if got := AWSZoneID(zone); got != want {
			t.Errorf("AWSZoneID(%q) = %q, want %q", zone, got, want)
		}
	}
}
