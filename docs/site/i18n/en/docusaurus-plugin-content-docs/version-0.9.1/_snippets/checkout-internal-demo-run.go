package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Run exercises the public endpoints over TCP. It has no access to the pool.
func Run(ctx context.Context, baseURL string, out io.Writer) error {
	client := &http.Client{Timeout: 8 * time.Second}
	defer client.CloseIdleConnections()
	type problem struct{ Code, Outcome string }
	send := func(method, path string, dst any, failure *problem) (int, error) {
		req, err := http.NewRequestWithContext(ctx, method, baseURL+path, nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer demo-clerk")
		res, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			dst = failure
		}
		return res.StatusCode, json.NewDecoder(res.Body).Decode(dst)
	}
	for _, id := range []string{"O-7", "O-7", "O-8"} {
		path := "/orders/" + id
		var result struct{ OrderID, Status string }
		var failure problem
		status, err := send("POST", path+"/checkout", &result, &failure)
		if err != nil {
			return err
		}
		var outcome string
		switch {
		case status == 200 && result.OrderID == id && result.Status == "confirmed":
			outcome = "committed"
		case status == 409 && failure.Code == "ORDER_ALREADY_CONFIRMED" && failure.Outcome == "rolled_back":
			outcome = "already-confirmed"
		case status == 500 && failure.Code == "RECEIPT_CHECK_FAILED" && failure.Outcome == "rolled_back":
			outcome = "receipt-failed"
		default:
			return fmt.Errorf("checkout %s: HTTP %d %s %s", id, status, failure.Code, failure.Outcome)
		}

		var view struct {
			OrderID, Status        string
			Version, Discount, Due int64
			Receipts               *int
		}
		status, err = send("GET", path, &view, &failure)
		if err != nil {
			return err
		}
		if status != 200 || view.OrderID != id || view.Receipts == nil {
			return fmt.Errorf("query %s: HTTP %d", id, status)
		}
		if _, err = fmt.Fprintf(out, "%s %s status=%s version=%d discount=%d due=%d receipts=%d\n", id, outcome, view.Status, view.Version, view.Discount, view.Due, *view.Receipts); err != nil {
			return err
		}
	}
	return nil
}
