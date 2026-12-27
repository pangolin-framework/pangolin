package bootstrap

import (
	"context"
	"time"

	"example.com/pangolin-basics/checkout/application"
	"example.com/pangolin-basics/checkout/domain"
	"example.com/pangolin-basics/checkout/infrastructure"
	"example.com/pangolin-basics/checkout/internal/demo"
	eventdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Open optionally supplies a different database constructor for this host.
type CheckoutModule struct {
	Open func() (*sqlite.Resource, func(context.Context) error, error)
}

func (*CheckoutModule) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "checkout", Version: "1.0.0"}
}

func (m *CheckoutModule) Configure(b module.RootBuilder) error {
	open := m.Open
	if open == nil {
		open = openDatabase
	}
	confirm := module.Contract[application.Confirmation]()
	inquiry := module.Contract[application.Inquiry]()
	return module.Register(b.Services()).
		Singleton(open).
		Singleton(func(db *sqlite.Resource) database.Dialect { return db.Dialect() }).
		Singleton(infrastructure.NewOrders).
		Singleton(func(d database.Dialect) infrastructure.Receipts { return infrastructure.Receipts{Dialect: d} }).
		Singleton(newBus).
		Singleton(newWorkUnits).
		Singleton(func() application.MembershipLookup { return demo.Member }).
		Singleton(func() domain.DiscountPolicy { return domain.DiscountPolicy{} }).
		Operation(application.NewCheckout, module.As(confirm)).
		Operation(application.NewOrders, module.As(inquiry)).
		Export(confirm, inquiry).
		Err()
}

// Only the demo initializes the schema during startup.
func (*CheckoutModule) Start(ctx context.Context, rt module.Runtime) error {
	db, err := module.Resolve[*sqlite.Resource](ctx, rt.Services())
	if err != nil {
		return err
	}
	return demo.Prepare(ctx, db.Pool())
}

func openDatabase() (*sqlite.Resource, func(context.Context) error, error) {
	db, err := sqlite.Open(sqlite.Config{Path: "checkout", Memory: true})
	if err != nil {
		return nil, nil, err
	}
	return db, func(context.Context) error { return db.Pool().Close() }, nil
}

func newBus(receipts infrastructure.Receipts) (*local.Bus, error) {
	return local.NewBus(local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 4},
		local.Handler{Event: domain.OrderConfirmed{}, Priority: 10, Handle: func(work context.Context, value any) error {
			return receipts.Record(work, value.(domain.OrderConfirmed))
		}},
		local.Handler{Event: domain.OrderConfirmed{}, Priority: 20, Handle: demo.CheckReceipt},
	)
}

// DI constructors return a concrete type. Consumers use the embedded port.
type workUnits struct{ uow.UnitOfWorkManager }

func newWorkUnits(db *sqlite.Resource, bus *local.Bus) (workUnits, error) {
	manager, err := uow.NewManager(&eventdb.Resource{Base: db, Local: bus}, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	return workUnits{manager}, err
}
