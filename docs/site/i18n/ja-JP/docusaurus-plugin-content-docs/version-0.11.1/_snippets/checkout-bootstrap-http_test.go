package bootstrap

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCheckoutHTTP(t *testing.T) {
	url, db := startAPI(t)
	client := &http.Client{Timeout: 8 * time.Second}
	defer client.CloseIdleConnections()

	call := func(method, path, token, body string, status int, code string) string {
		t.Helper()
		req, err := http.NewRequest(method, url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status {
			t.Fatalf("%s %s: %d %s %v", method, path, res.StatusCode, raw, err)
		}
		if code != "" {
			var p struct {
				Code, Outcome, TransactionCode, OperationID string
				Status                                      int
			}
			if res.Header.Get("Content-Type") != "application/problem+json" || json.Unmarshal(raw, &p) != nil || p.Status != status || p.Code != code {
				t.Fatalf("problem: %s", raw)
			}
			if status == 409 || status == 500 {
				want := "UOW_ROLLED_BACK"
				if status == 500 {
					want = "UOW_ROLLBACK_ONLY"
				}
				if p.Outcome != "rolled_back" || p.TransactionCode != want || p.OperationID == "" {
					t.Fatalf("transaction: %s", raw)
				}
			}
		}
		return strings.TrimSpace(string(raw))
	}
	const path = "/orders/O-7/checkout"
	const clerk = "demo-clerk"
	call("POST", path, "", "", 401, "UNAUTHENTICATED")
	call("GET", "/orders/O-7", "", "", 401, "UNAUTHENTICATED")
	call("POST", "/orders/invalid/checkout", clerk, "", 400, "INVALID_ORDER_ID")
	call("POST", path, "bad", "", 401, "UNAUTHENTICATED")
	call("POST", path, "demo-reader", "", 403, "FORBIDDEN")
	call("POST", path, clerk, `{"discount":999}`, 400, "INVALID_REQUEST")
	call("POST", path+"?tenant=other", clerk, "", 400, "INVALID_REQUEST")
	call("GET", "/orders/O-99", clerk, "", 404, "ORDER_NOT_FOUND")
	call("POST", "/orders/O-99/checkout", clerk, "", 404, "ORDER_NOT_FOUND")
	if got := call("POST", path, clerk, "", 200, ""); got != `{"orderId":"O-7","status":"confirmed","version":2,"discount":100,"due":900}` {
		t.Fatal(got)
	}
	call("POST", path, clerk, "", 409, "ORDER_ALREADY_CONFIRMED")
	call("POST", "/orders/O-8/checkout", clerk, "", 500, "RECEIPT_CHECK_FAILED")
	for _, tc := range []struct {
		id, want string
		receipts int
	}{
		{"O-7", `{"orderId":"O-7","status":"confirmed","version":2,"discount":100,"due":900,"receipts":1}`, 1},
		{"O-8", `{"orderId":"O-8","status":"draft","version":1,"discount":0,"due":0,"receipts":0}`, 0},
	} {
		if got := call("GET", "/orders/"+tc.id, "demo-reader", "", 200, ""); got != tc.want {
			t.Fatal(got)
		}
		var count int
		err := db.Pool().QueryRow("SELECT COUNT(*) FROM receipts WHERE tenant_id='shop' AND scope_kind='tenant' AND scope_id='shop' AND order_id=?", tc.id).Scan(&count)
		if err != nil || count != tc.receipts {
			t.Fatalf("%s: receipts=%d, err=%v", tc.id, count, err)
		}
	}
}
