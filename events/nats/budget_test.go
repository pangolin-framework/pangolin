package nats

import (
	"errors"
	"github.com/nats-io/nats.go"
	"strings"
	"testing"
)

func TestPublisherBudget(t *testing.T) {
	for _, limit := range []int64{0, -1} {
		if _, e := PayloadAdmission("events", limit); e == nil {
			t.Fatal("invalid limit")
		}
	}
	if _, e := PayloadAdmission("", 1); e == nil {
		t.Fatal("empty stream")
	}
	check, e := PayloadAdmission("events", 512)
	if e != nil || check("id", 12) != nil || !errors.Is(check("id", 512), nats.ErrMaxPayload) || check(strings.Repeat("x", 500), 12) == nil {
		t.Fatal(e)
	}
}
