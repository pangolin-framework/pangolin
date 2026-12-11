// This program is compiled twice: against the immutable v0.5.0 tree and the
// candidate tree. It uses public framework APIs to create and resume real data.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type authority struct{}

func (authority) Kinds() []string { return []string{"tenant"} }
func (authority) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (authority) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func definitions() []serialnumber.Definition {
	disks := []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit), serialnumber.DiskSegment(serialnumber.DiskDigit), serialnumber.DiskSegment(serialnumber.DiskDigit)}
	return []serialnumber.Definition{
		{Name: "orders", DisplayName: "Historical orders", Start: "001", Segments: append([]serialnumber.Segment{serialnumber.LiteralSegment("ORD-")}, disks...)},
		{Name: "branches", Start: "001", Segments: append([]serialnumber.Segment{serialnumber.FieldSegment("branch", true), serialnumber.LiteralSegment("-")}, disks...)},
	}
}

func run() error {
	phase := flag.String("phase", "seed", "")
	file := flag.String("db", "", "")
	name := flag.String("name", "orders", "")
	key := flag.String("key", "TPE", "")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	resource, err := sqlite.Open(sqlite.Config{Path: *file, MaxOpen: 4})
	if err != nil {
		return err
	}
	//archguard:allow-raw-sql reason=historical fixture owns this disposable database connection lifetime
	defer resource.Pool().Close()
	d := resource.Dialect()
	if *phase == "seed" || *phase == "upgrade" {
		//archguard:allow-raw-sql reason=historical fixture applies schema migrations before business operations
		runner, err := migration.New(resource.Pool(), d, migration.JoinFS(map[string]fs.FS{"tenancy": tenancydb.MigrationsFor(d.Engine), "scope": migration.ScopeMigrationsFor(d.Engine), "sequence": sequence.MigrationsFor(d.Engine), "settings": settingsdb.MigrationsFor(d.Engine)}), 3000001, 5000000)
		if err != nil {
			return err
		}
		if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "tenancy", Directory: "tenancy"}, {Module: "scope", DependsOn: []string{"tenancy"}, Directory: "scope"}, {Module: "sequence", Directory: "sequence"}, {Module: "settings", Directory: "settings"}}); err != nil {
			return err
		}
	}
	sources := serialnumber.NewValueSourceRegistry()
	if err := sources.RegisterCodeSet("branch", "Branch", []serialnumber.CodeSetMember{{Code: "TPE", DisplayName: "Taipei"}, {Code: "KHH", DisplayName: "Kaohsiung"}}); err != nil {
		return err
	}
	if *phase == "upgrade" {
		return upgradeCounters(ctx, resource, sources)
	}
	//archguard:allow-raw-sql reason=fixture composition passes its owned database to the infrastructure settings store
	store, err := settingsdb.NewStore(resource.Pool(), d, nil)
	if err != nil {
		return err
	}
	service, err := serialnumber.NewService(store, sequence.NewStore(d), sources)
	if err != nil {
		return err
	}
	registry, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "history-user"}, "history-tenant", true
	}, authority{})
	if err != nil {
		return err
	}
	bound, err := registry.Bind(ctx, scope.ScopeRef{TenantID: "history-tenant", Kind: "tenant", ID: "history-tenant"})
	if err != nil {
		return err
	}
	manager, err := uow.NewManager(resource, uow.DefaultOptions{DefaultTimeout: 10 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable})
	if err != nil {
		return err
	}
	var numbers []string
	operation := func(work context.Context) error {
		switch *phase {
		case "seed":
			for _, def := range definitions() {
				if _, err := service.SaveDispenser(work, def, false); err != nil {
					return err
				}
			}
			for _, request := range []struct {
				name, key string
				count     int64
			}{{"orders", "", 7}, {"branches", "TPE", 3}, {"branches", "KHH", 2}} {
				values, err := service.NextBatch(work, request.name, map[string]string{"branch": request.key}, request.count)
				if err != nil {
					return err
				}
				numbers = append(numbers, values...)
			}
		case "update":
			def := definitions()[0]
			def.DisplayName = "Changed in another process"
			if _, err := service.SaveDispenser(work, def, false); err != nil {
				return err
			}
		case "next":
			number, err := service.Next(work, *name, map[string]string{"branch": *key})
			if err != nil {
				return err
			}
			numbers = append(numbers, number)
		default:
			return fmt.Errorf("unknown fixture phase %q", *phase)
		}
		return nil
	}
	// This caller declares Next retryable: it only allocates inside its own DB
	// transaction and exposes numbers after confirmed commit. Independent SQLite
	// processes can lose a read-to-write upgrade; retry only a known rollback
	// with SQLITE_BUSY, never Unknown and never seed/configuration updates.
	for attempt := 0; attempt < 8; attempt++ {
		numbers = nil
		err = manager.Within(bound, uow.Options{Mode: uow.ReadWrite}, operation)
		if err == nil {
			break
		}
		var failure uow.Error
		var sqliteCode interface{ Code() int }
		if *phase != "next" || !errors.As(err, &failure) || failure.Outcome() != uow.RolledBack || !errors.As(err, &sqliteCode) || sqliteCode.Code()&0xff != 5 {
			break
		}
		//archguard:allow-wall-clock reason=host process SQLite retry backoff shared with immutable v0.5.0 which has no kernel/clock package
		timer := time.NewTimer(time.Duration(attempt+1) * 10 * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
	if err != nil {
		return fmt.Errorf("%w (cause: %v)", err, errors.Unwrap(err))
	}
	return json.NewEncoder(os.Stdout).Encode(numbers)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
