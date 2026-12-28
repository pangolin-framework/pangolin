package identity

import (
	"testing"
	"time"
)

func TestSessionValueContract(t *testing.T) {
	ts := time.Unix(1, 0)
	original := Session{"s", "user", "tenant", 1, "hash", "ip", "ua", false, true, ts, ts, ts}
	if !original.MFAVerified || original.Revoked || original.AccountID != "user" {
		t.Fatal("session shape changed")
	}
}
