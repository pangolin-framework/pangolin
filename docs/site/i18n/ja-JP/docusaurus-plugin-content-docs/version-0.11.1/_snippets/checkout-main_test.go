package main

import (
	"bytes"
	"context"
	"testing"

	"example.com/pangolin-basics/checkout/bootstrap"
)

func TestCheckoutFlow(t *testing.T) {
	var out bytes.Buffer
	if err := bootstrap.Run(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	const want = `O-7 committed status=confirmed version=2 discount=100 due=900 receipts=1
O-7 already-confirmed status=confirmed version=2 discount=100 due=900 receipts=1
O-8 receipt-failed status=draft version=1 discount=0 due=0 receipts=0
`
	if out.String() != want {
		t.Fatalf("stored results:\n%s\nwant:\n%s", out.String(), want)
	}
}
