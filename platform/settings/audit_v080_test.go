package settings_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/settings"
)

// D-11: An escaped WritableProvider from MemoryProvider.RunAtomic MUST fail
// closed with ErrTxClosed and never mutate committed state or trigger a data race.
func TestAuditD11MemoryRunAtomicEscapedViewClosed(t *testing.T) {
	ctx := context.Background()
	p := settings.NewMemoryProvider(nil)
	layer := settings.Layer{}

	var escaped settings.WritableProvider
	if err := p.RunAtomic(ctx, func(tx settings.WritableProvider) error {
		escaped = tx
		_, err := tx.Put(ctx, layer, "k1", json.RawMessage(`"committed"`))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := escaped.Put(ctx, layer, "k1", json.RawMessage(`"corrupted"`)); !errors.Is(err, settings.ErrTxClosed) {
		t.Fatalf("escaped Put = %v, want ErrTxClosed", err)
	}
	if _, err := escaped.Delete(ctx, layer, "k1"); !errors.Is(err, settings.ErrTxClosed) {
		t.Fatalf("escaped Delete = %v, want ErrTxClosed", err)
	}
	if _, err := escaped.Read(ctx, []settings.Layer{layer}, "k1"); !errors.Is(err, settings.ErrTxClosed) {
		t.Fatalf("escaped Read = %v, want ErrTxClosed", err)
	}
	if _, err := escaped.ReadDetailed(ctx, []settings.Layer{layer}, "k1"); !errors.Is(err, settings.ErrTxClosed) {
		t.Fatalf("escaped ReadDetailed = %v, want ErrTxClosed", err)
	}

	// Concurrent reads on committed provider + escaped writes must not race or mutate.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = escaped.Put(ctx, layer, "k1", json.RawMessage(`"race"`))
		}()
		go func() {
			defer wg.Done()
			snap, err := p.Read(ctx, []settings.Layer{layer}, "k1")
			if err != nil || len(snap.Values) != 1 || string(snap.Values[0]) != `"committed"` {
				t.Errorf("unexpected committed value: %+v err=%v", snap, err)
			}
		}()
	}
	wg.Wait()

	// Also verify error & panic paths close the transaction view cleanly.
	var escapedErr settings.WritableProvider
	boom := errors.New("abort")
	if err := p.RunAtomic(ctx, func(tx settings.WritableProvider) error {
		escapedErr = tx
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}
	if _, err := escapedErr.Put(ctx, layer, "k2", json.RawMessage(`"x"`)); !errors.Is(err, settings.ErrTxClosed) {
		t.Fatalf("escaped error-path Put = %v, want ErrTxClosed", err)
	}
}
