package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func upgradeCounters(ctx context.Context, resource *sqlite.Resource, sources *serialnumber.ValueSourceRegistry) error {
	//archguard:allow-raw-sql reason=offline historical counter migration requires the fixture-owned database before business operations
	report, err := serialnumber.MigrateV050CountersStrict(ctx, resource.Pool(), resource.Dialect(), definitions(), sources, map[string][]map[string]string{"branches": {{"branch": "TPE"}, {"branch": "KHH"}}}, serialnumber.V050MigrationOptions{Strict: true})
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}
