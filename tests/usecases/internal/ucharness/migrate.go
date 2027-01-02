package ucharness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	approvaldb "github.com/pangolin-framework/pangolin/modules/approval/database"
	deviceauthdb "github.com/pangolin-framework/pangolin/modules/deviceauth/database"
	filemgmtdb "github.com/pangolin-framework/pangolin/modules/filemanagement/database"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	maildb "github.com/pangolin-framework/pangolin/modules/mail/database"
	mailtemplatedb "github.com/pangolin-framework/pangolin/modules/mailtemplate/database"
	notificationdb "github.com/pangolin-framework/pangolin/modules/notification/database"
	objectlockingdb "github.com/pangolin-framework/pangolin/modules/objectlocking/database"
	objectmetadatadb "github.com/pangolin-framework/pangolin/modules/objectmetadata/database"
	objecttagsdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	objectversioningdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/modules/organization"
	processmanagerdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
	pubkeyauthdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	sharelinkdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	tenantmgmtdb "github.com/pangolin-framework/pangolin/modules/tenantmanagement/database"
	webhookdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	workflowdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	tenantdbdb "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/platform/audit"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	definitionsdb "github.com/pangolin-framework/pangolin/platform/definitions/database"
	featuresdb "github.com/pangolin-framework/pangolin/platform/features/database"
	i18ndb "github.com/pangolin-framework/pangolin/platform/i18n/database"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	statemachinedb "github.com/pangolin-framework/pangolin/platform/statemachine/database"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

// MigrationSource pairs a module's migration metadata with its embedded SQL filesystem.
type MigrationSource struct {
	Module    string
	DependsOn []string
	FS        fs.FS
}

const (
	MinMigrationVersion int64 = 3000001
	MaxMigrationVersion int64 = 4990002
)

// Migrate applies real framework migrations via migration.New(..., JoinFS(...)).
func Migrate(t *testing.T, env *Env, sources ...MigrationSource) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	if err := ApplyMigrations(ctx, env, sources...); err != nil {
		t.Fatalf("Migrate(%s): %v", env.Name, err)
	}
}

// AssertMigrationLedger compares exact versions and normalized source checksums,
// independently of the migration runner's compatibility/window checks.
func AssertMigrationLedger(t *testing.T, env *Env, sources ...MigrationSource) {
	t.Helper()
	expected := map[int64]string{}
	for _, source := range sources {
		files, err := fs.ReadDir(source.FS, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".sql") {
				continue
			}
			prefix, _, _ := strings.Cut(file.Name(), "_")
			version, err := strconv.ParseInt(prefix, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := fs.ReadFile(source.FS, file.Name())
			if err != nil {
				t.Fatal(err)
			}
			if _, exists := expected[version]; exists {
				t.Fatalf("duplicate expected migration %d", version)
			}
			expected[version] = fmt.Sprintf("%x", sha256.Sum256(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))))
		}
	}
	condition := "is_applied=1"
	if env.Engine == Postgres {
		condition = "is_applied=true"
	}
	ledger := env.Observer.Table("pangolin", "goose_db_version")
	rows := env.Observer.Rows(t, "SELECT version_id FROM "+ledger+" WHERE "+condition+" AND version_id>0")
	actual := map[int64]bool{}
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			t.Fatal(err)
		}
		if actual[version] {
			t.Fatalf("duplicate applied migration %d", version)
		}
		actual[version] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if len(expected) != len(actual) {
		t.Fatalf("migration ledger size: actual=%d expected=%d", len(actual), len(expected))
	}
	checksums := env.Observer.Table("pangolin", "migration_checksums")
	if env.Observer.Count(t, checksums, "") != int64(len(expected)) {
		t.Fatal("unexpected checksum ledger entries")
	}
	for version, digest := range expected {
		if !actual[version] {
			t.Fatalf("missing migration %d", version)
		}
		var actualDigest string
		if err := env.Observer.Row("SELECT sha256 FROM "+checksums+" WHERE version_id="+env.Dialect.Placeholder(1), version).Scan(&actualDigest); err != nil {
			t.Fatal(err)
		}
		if actualDigest != digest {
			t.Fatalf("migration %d checksum mismatch", version)
		}
	}
}

// ApplyMigrations applies the given framework migrations and returns any error.
func ApplyMigrations(ctx context.Context, env *Env, sources ...MigrationSource) error {
	fsMap := make(map[string]fs.FS, len(sources))
	mods := make([]migration.ModuleMigrations, 0, len(sources))
	for _, s := range sources {
		fsMap[s.Module] = s.FS
		mods = append(mods, migration.ModuleMigrations{
			Module:    s.Module,
			DependsOn: s.DependsOn,
			Directory: s.Module,
		})
	}
	joined := migration.JoinFS(fsMap)
	runner, err := migration.New(env.MigrationDB(), env.Dialect, joined, MinMigrationVersion, MaxMigrationVersion)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, mods)
}

// MigrateAll applies all core, platform, security, and business module framework migrations.
func MigrateAll(t *testing.T, env *Env) {
	t.Helper()
	Migrate(t, env, AllFrameworkMigrations(env.Engine)...)
}

// Standard migration source builders for each framework module.

func TenancyMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "tenancy", FS: tenancydb.MigrationsFor(e)}
}

func AuditMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "audit", DependsOn: []string{"tenancy"}, FS: audit.MigrationsFor(e)}
}

func AuditChainMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "audit_chain", DependsOn: []string{"audit"}, FS: audit.ChainMigrationsFor(e)}
}

func ScopeMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "scope", DependsOn: []string{"tenancy"}, FS: migration.ScopeMigrationsFor(e)}
}

func OrganizationMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "organization", DependsOn: []string{"scope"}, FS: organization.MigrationsFor(e)}
}

func EventsMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "events", DependsOn: []string{"scope"}, FS: eventsdb.MigrationsFor(e)}
}

func IdempotencyMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "idempotency", DependsOn: []string{"scope"}, FS: idempotency.MigrationsFor(e)}
}

func JobsMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "jobs", DependsOn: []string{"scope"}, FS: jobsdb.MigrationsFor(e)}
}

func JobsCronMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "jobs_cron", DependsOn: []string{"jobs"}, FS: jobsdb.CronMigrationsFor(e)}
}

func KeyringMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "keyring", DependsOn: []string{"tenancy"}, FS: keyringdb.MigrationsFor(e)}
}

func PolicyMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "policy", DependsOn: []string{"tenancy"}, FS: policydb.MigrationsFor(e)}
}

func SettingsMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "settings", DependsOn: []string{"scope"}, FS: settingsdb.MigrationsFor(e)}
}

func IdentityMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "identity", DependsOn: []string{"tenancy"}, FS: identitydb.MigrationsFor(e)}
}

func APIKeyMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "apikey", DependsOn: []string{"tenancy"}, FS: apikeydb.MigrationsFor(e)}
}

func DeviceAuthMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "deviceauth", DependsOn: []string{"tenancy"}, FS: deviceauthdb.MigrationsFor(e)}
}

func PubKeyAuthMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "pubkeyauth", DependsOn: []string{"tenancy"}, FS: pubkeyauthdb.MigrationsFor(e)}
}

func I18nMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "i18n", DependsOn: []string{"tenancy"}, FS: i18ndb.MigrationsFor(e)}
}

func FeaturesMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "features", DependsOn: []string{"tenancy"}, FS: featuresdb.MigrationsFor(e)}
}

func BlobMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "blob", DependsOn: []string{"scope"}, FS: blobdb.MigrationsFor(e)}
}

func WebhookMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "webhook", DependsOn: []string{"scope"}, FS: webhookdb.MigrationsFor(e)}
}

func SharelinkMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "sharelink", DependsOn: []string{"scope"}, FS: sharelinkdb.MigrationsFor(e)}
}

func StateMachineMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "statemachine", DependsOn: []string{"scope"}, FS: statemachinedb.MigrationsFor(e)}
}

func SequenceMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "sequence", DependsOn: []string{"tenancy"}, FS: sequence.MigrationsFor(e)}
}

func ObjectTagsMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "objecttags", DependsOn: []string{"scope"}, FS: objecttagsdb.MigrationsFor(e)}
}

func ObjectVersioningMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "objectversioning", DependsOn: []string{"scope"}, FS: objectversioningdb.MigrationsFor(e)}
}

func WorkflowMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "workflow", DependsOn: []string{"scope"}, FS: workflowdb.MigrationsFor(e)}
}

func ProcessManagerMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "processmanager", DependsOn: []string{"scope"}, FS: processmanagerdb.MigrationsFor(e)}
}

func DefinitionsMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "definitions", DependsOn: []string{"tenancy"}, FS: definitionsdb.MigrationsFor(e)}
}

func TenantDBMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "tenantdb", DependsOn: []string{"tenancy"}, FS: tenantdbdb.MigrationsFor(e)}
}

func ScopeCatalogOpenMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "scopecatalog", DependsOn: []string{"scope"}, FS: scopecatalog.MigrationsFor(e)}
}

func DeclarativeScopesMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "declarative_scopes", DependsOn: []string{"scope"}, FS: hierarchy.DeclarativeMigrationsFor(e)}
}

func ObjectMetadataMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "objectmetadata", DependsOn: []string{"scope"}, FS: objectmetadatadb.MigrationsFor(e)}
}

func ObjectLockingMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "objectlocking", DependsOn: []string{"scope"}, FS: objectlockingdb.MigrationsFor(e)}
}

func NotificationMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "notification", DependsOn: []string{"scope"}, FS: notificationdb.MigrationsFor(e)}
}

func MailMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "mail", DependsOn: []string{"scope"}, FS: maildb.MigrationsFor(e)}
}

func MailTemplateMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "mailtemplate", DependsOn: []string{"scope"}, FS: mailtemplatedb.MigrationsFor(e)}
}

func FileManagementMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "filemanagement", DependsOn: []string{"scope"}, FS: filemgmtdb.MigrationsFor(e)}
}

func ApprovalMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "approval", DependsOn: []string{"scope"}, FS: approvaldb.MigrationsFor(e)}
}

func TenantManagementMigration(e database.Engine) MigrationSource {
	return MigrationSource{Module: "tenantmanagement", DependsOn: []string{"tenancy"}, FS: tenantmgmtdb.MigrationsFor(e)}
}

// AllFrameworkMigrations returns every core/platform/module migration in valid DAG order.
func AllFrameworkMigrations(e database.Engine) []MigrationSource {
	return []MigrationSource{
		TenancyMigration(e),
		AuditMigration(e),
		ScopeMigration(e),
		OrganizationMigration(e),
		EventsMigration(e),
		IdempotencyMigration(e),
		JobsMigration(e),
		KeyringMigration(e),
		PolicyMigration(e),
		SettingsMigration(e),
		IdentityMigration(e),
		APIKeyMigration(e),
		DeviceAuthMigration(e),
		I18nMigration(e),
		FeaturesMigration(e),
		BlobMigration(e),
		AuditChainMigration(e),
		JobsCronMigration(e),
		WebhookMigration(e),
		SharelinkMigration(e),
		StateMachineMigration(e),
		SequenceMigration(e),
		ObjectTagsMigration(e),
		ObjectVersioningMigration(e),
		WorkflowMigration(e),
		ProcessManagerMigration(e),
		DefinitionsMigration(e),
		TenantDBMigration(e),
		PubKeyAuthMigration(e),
	}
}
