// Package scaffold implements the version-bound pangolin developer CLI.
package scaffold

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"go/token"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	_ "modernc.org/sqlite"
)

const Version = "0.12.0-dev"

type commandError struct {
	message string
	cause   error
}

func (e commandError) Error() string { return e.message }
func (e commandError) Unwrap() error { return e.cause }

//go:embed all:assets
var assets embed.FS

type ProjectArchguard struct {
	AllowedExternalModules []string            `json:"allowedExternalModules,omitempty"`
	AllowedDirectives      map[string][]string `json:"allowedDirectives,omitempty"`
	StrictAuthzDesign      bool                `json:"strictAuthzDesign,omitempty"`
}

type Project struct {
	Name        string              `json:"name"`
	Version     string              `json:"version"`
	Profile     string              `json:"profile"`
	PostgresRLS string              `json:"postgres_rls,omitempty"`
	Realtime    bool                `json:"realtime,omitempty"`
	Modules     map[string][]string `json:"modules"`
	Archguard   *ProjectArchguard   `json:"archguard,omitempty"`
}
type CLI struct {
	Dir                 string
	In                  io.Reader
	Out, Err            io.Writer
	Command             func(context.Context, string, ...string) ([]byte, error)
	HTTPClient          HTTPDoer
	PingDatabase        func(context.Context, string) error
	ReadMigrationLedger func(context.Context, string) ([]MigrationLedgerEntry, error)
	Clock               clock.Clock
	ReadSecret          func(context.Context) (string, error)
	SecretStoreFactory  func(storeKind, service, baseDir string) (config.SecretStore, error)
}

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
var projectPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

func (c CLI) Run(ctx context.Context, args []string) int {
	if c.Out == nil {
		c.Out = io.Discard
	}
	if c.Err == nil {
		c.Err = io.Discard
	}
	err := c.run(ctx, args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(c.Err, err)
		return 1
	}
	return 0
}
func (c CLI) flags(name string, args []string, setup func(*flag.FlagSet)) (*flag.FlagSet, error) {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(c.Out)
	setup(f)
	err := f.Parse(args)
	return f, err
}
func (c CLI) run(ctx context.Context, args []string) error {
	if ctx == nil {
		return errors.New("context required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(c.Out, "pangolin "+Version+"\nnew NAME --template modular-monolith [--with organization] [--realtime] [--postgres-rls=enforced|app_only]\nmodule add NAME [--depends persistence,authorization] [--preset service|crud|scope] [--kind SCOPE_KIND] [--parent PARENT_KIND] [--authority local|external]\nmigrate create NAME --module MODULE\nmigrate status\nmigrate reconcile-rls --mode=enforced|app_only [--dsn DSN]\nsecrets <set|get|remove|list|clear> [--store user-secrets|oskeyring] [--service NAME] [--dir PATH]\nseed [--tenant ID] [--module NAME] [--dry-run]\ncheck [--json]\ndoctor [--live]\ngenerate openapi\nupgrade plan\nupgrade --dry-run\nupgrade runtime\nupgrade verify\nEach command accepts --help.")
		return nil
	}
	if args[0] == "--version" && len(args) == 1 {
		fmt.Fprintln(c.Out, Version)
		return nil
	}
	switch args[0] {
	case "new":
		return c.newProject(ctx, args[1:])
	case "module":
		if len(args) > 1 && args[1] == "add" {
			return c.addModule(args[2:])
		}
	case "migrate":
		if len(args) > 1 {
			switch args[1] {
			case "create":
				return c.createMigration(args[2:])
			case "status":
				return c.status(ctx, args[2:])
			case "reconcile-rls":
				return c.reconcileRLS(ctx, args[2:])
			}
		}
	case "check":
		return c.checkProject(args[1:])
	case "secrets":
		return c.secrets(ctx, args[1:])
	case "doctor":
		return c.doctor(ctx, args[1:])
	case "seed":
		return c.seed(ctx, args[1:])
	case "generate":
		if len(args) > 1 && args[1] == "openapi" {
			return c.openapi(args[2:])
		}
	case "upgrade":
		if len(args) > 1 && args[1] == "--help" {
			fmt.Fprintln(c.Out, "upgrade plan\nupgrade --dry-run\nupgrade runtime\nupgrade verify")
			return nil
		}
		return c.upgrade(ctx, args[1:])
	}
	if len(args) == 2 && args[1] == "--help" {
		fmt.Fprintln(c.Out, "Use pangolin --help for supported subcommands.")
		return nil
	}
	return errors.New("unknown command; use pangolin --help")
}
func splitName(args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, errors.New("name required")
	}
	if args[0] == "--help" {
		return "", nil, flag.ErrHelp
	}
	if !namePattern.MatchString(args[0]) || token.Lookup(args[0]).IsKeyword() || args[0] == "main" {
		return "", nil, errors.New("name must be lowercase letters, digits or underscore, starting with a letter")
	}
	return args[0], args[1:], nil
}
func splitProjectName(args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, errors.New("project name required")
	}
	if args[0] == "--help" {
		return "", nil, flag.ErrHelp
	}
	if !projectPattern.MatchString(args[0]) {
		return "", nil, errors.New("project name must start with a lowercase letter and contain lowercase letters, digits, underscore or hyphen")
	}
	return args[0], args[1:], nil
}
func (c CLI) project() (Project, error) {
	var p Project
	info, err := os.Lstat(filepath.Join(c.Dir, "pangolin.json"))
	if err != nil || !info.Mode().IsRegular() {
		return p, errors.New("regular pangolin.json required")
	}
	raw, err := os.ReadFile(filepath.Join(c.Dir, "pangolin.json"))
	if err != nil {
		return p, errors.New("run inside a pangolin project")
	}
	if json.Unmarshal(raw, &p) != nil || !projectPattern.MatchString(p.Name) || p.Version != Version || p.Profile != "tenant-only" && p.Profile != "organization-enabled" || p.Modules == nil {
		return p, errors.New("invalid or incompatible pangolin.json")
	}
	if err = validateModules(p.Modules); err != nil {
		return p, err
	}
	return p, nil
}
func validateModules(modules map[string][]string) error {
	r := module.NewRegistry()
	for name, deps := range modules {
		if !namePattern.MatchString(name) {
			return errors.New("invalid module name")
		}
		m := module.Module{Name: name, Version: Version}
		for _, d := range deps {
			m.DependsOn = append(m.DependsOn, module.Dependency{Name: d, VersionConstraint: "=" + Version})
		}
		if err := r.Register(m); err != nil {
			return err
		}
	}
	_, err := r.Plan()
	return err
}
func jsonBytes(v any) []byte { b, _ := json.MarshalIndent(v, "", "  "); return append(b, '\n') }
func writeFile(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0644)
}
func exclusive(path string, raw []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	return errors.Join(err, f.Close())
}

// safeDirectory rejects symlinked ancestors before writing command-owned files.
func (c CLI) safeDirectory(relative string) error {
	current := c.Dir
	for _, part := range strings.Split(filepath.Clean(relative), string(filepath.Separator)) {
		if part == "." {
			continue
		}
		if part == ".." {
			return errors.New("path escapes project")
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return errors.New("unsafe project directory")
		}
	}
	return nil
}
func (c CLI) newProject(ctx context.Context, args []string) error {
	name, rest, err := splitProjectName(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(c.Out, "new NAME --template modular-monolith [--with organization] [--realtime]")
		}
		return err
	}
	var template, with, postgresRLS string
	var realtime bool
	f, err := c.flags("new", rest, func(f *flag.FlagSet) {
		f.StringVar(&template, "template", "modular-monolith", "project template")
		f.StringVar(&with, "with", "", "optional organization module")
		f.BoolVar(&realtime, "realtime", false, "include the optional SignalR endpoint")
		f.StringVar(&postgresRLS, "postgres-rls", "enforced", "PostgreSQL RLS mode: enforced or app_only")
	})
	if err != nil {
		return err
	}
	if f.NArg() != 0 || template != "modular-monolith" || with != "" && with != "organization" {
		return errors.New("unsupported template or module option")
	}
	rlsMode, err := dbport.ParseRLSMode(postgresRLS)
	if err != nil {
		return fmt.Errorf("invalid --postgres-rls %q: expected enforced or app_only", postgresRLS)
	}
	target := filepath.Join(c.Dir, name)
	if _, err = os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return errors.New("target already exists; no files changed")
	}
	stage, err := os.MkdirTemp(c.Dir, ".pangolin-new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	profile := "tenant-only"
	if with == "organization" {
		profile = "organization-enabled"
	}
	projectFiles, err := embeddedProjectFilesWithRLS(name, profile, realtime, string(rlsMode))
	if err != nil {
		return err
	}
	orderedDestinations := make([]string, 0, len(projectFiles))
	for destination := range projectFiles {
		orderedDestinations = append(orderedDestinations, destination)
	}
	sort.Strings(orderedDestinations)
	for _, destination := range orderedDestinations {
		if err := writeFile(filepath.Join(stage, filepath.FromSlash(destination)), projectFiles[destination]); err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}
	manifest := map[string]string{}
	if err = filepath.WalkDir(filepath.Join(stage, "framework"), func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		raw, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		relative, e := filepath.Rel(stage, path)
		if e != nil {
			return e
		}
		manifest[filepath.ToSlash(relative)] = fmt.Sprintf("%x", sha256.Sum256(raw))
		return nil
	}); err != nil {
		return err
	}
	if err = writeFile(filepath.Join(stage, "runtime-manifest.json"), jsonBytes(manifest)); err != nil {
		return err
	}
	if err = writeFile(filepath.Join(stage, "AGENTS.md"), []byte(generatedProjectAgentsMD(name, profile, realtime))); err != nil {
		return err
	}
	if err = writeFile(filepath.Join(stage, "CLAUDE.md"), []byte(generatedClaudeMD(name))); err != nil {
		return err
	}
	if err = writeFile(filepath.Join(stage, ".github", "copilot-instructions.md"), []byte(generatedCopilotInstructionsMD(name))); err != nil {
		return err
	}
	if err = writeFile(filepath.Join(stage, ".cursor", "rules", "pangolin.mdc"), []byte(generatedCursorRulesMDC(name))); err != nil {
		return err
	}
	if err = writeFile(filepath.Join(stage, ".githooks", "pre-commit"), []byte("#!/bin/sh\nset -e\npangolin check\n")); err != nil {
		return err
	}
	if err = writeFile(filepath.Join(stage, "archguard_test.go"), []byte(generatedArchguardTest(name))); err != nil {
		return err
	}
	p := Project{Name: name, Version: Version, Profile: profile, PostgresRLS: string(rlsMode), Realtime: realtime, Modules: map[string][]string{"persistence": {}, "authorization": {}, "bookstore": {"persistence", "authorization"}}}
	if with != "" {
		p.Modules["organization"] = []string{"persistence", "authorization"}
	}
	if realtime {
		p.Modules["realtime"] = []string{"authorization"}
	}
	if err = writeFile(filepath.Join(stage, "pangolin.json"), jsonBytes(p)); err != nil {
		return err
	}
	if err = writeRegistry(stage, p); err != nil {
		return err
	}
	if err = renameProjectStage(ctx, c.Clock, stage, target); err != nil {
		return err
	}
	fmt.Fprintln(c.Out, "Created", name, "profile", profile, "runtime", Version)
	return nil
}

// renameProjectStage retries transient Windows antivirus/indexer directory locks
// on freshly staged project trees without masking real filesystem errors.
func renameProjectStage(ctx context.Context, clk clock.Clock, stage, target string) error {
	err := os.Rename(stage, target)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	tc := clock.EffectiveTimer(clk)
	for i := 0; i < 6 && errors.Is(err, os.ErrPermission); i++ {
		if sleepErr := tc.Sleep(ctx, 25*time.Millisecond); sleepErr != nil {
			return err
		}
		err = os.Rename(stage, target)
	}
	return err
}

// registryBytes emits the version-bound generated modules root file in the
// root-mode form: an exported UserRoot aggregator whose DependsOn declares
// every user module Type, plus ForRoot() returning the instances handed to
// StartRoot. Framework composition (pools, registry, HTTP) stays in the app
// template; user modules depend only on each other and their own services.
func registryBytes(p Project) ([]byte, error) {
	names := make([]string, 0, len(p.Modules))
	for name := range p.Modules {
		names = append(names, name)
	}
	sort.Strings(names)
	var imports, refs strings.Builder
	for _, name := range names {
		if name == "persistence" || name == "authorization" || name == "bookstore" || (name == "organization" && p.Profile == "organization-enabled") || (name == "realtime" && p.Realtime) {
			continue
		}
		fmt.Fprintf(&imports, "m_%s %q\n", name, "example.com/"+p.Name+"/modules/"+name)
		fmt.Fprintf(&refs, "module.Of[m_%s.Module](),\n", name)
	}
	raw := "package modules\nimport (\n\"github.com/pangolin-framework/pangolin/kernel/module\"\n" + imports.String() + ")\n" +
		"\n// UserRoot aggregates every user module as one typed root dependency;\n" +
		"// the loader plans and dedupes reachable Types exactly once.\n" +
		"type UserRoot struct{}\n" +
		"func (UserRoot) ModuleMetadata() module.Metadata { return module.Metadata{Name: \"user-modules\"} }\n" +
		"func (UserRoot) DependsOn() []module.Ref { return []module.Ref{\n" + refs.String() + "} }\n" +
		"\n// ForRoot returns the user root instances handed to runtime.StartRoot.\n" +
		"func ForRoot() []any { return []any{&UserRoot{}} }\n"
	out, err := format.Source([]byte(raw))
	if err != nil {
		return nil, err
	}
	return out, nil
}
func writeRegistry(root string, p Project) error {
	raw, err := registryBytes(p)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(root, "modules", "registry.go"), raw)
}
func (c CLI) addModule(args []string) error {
	name, rest, err := splitName(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(c.Out, "module add NAME [--depends persistence,authorization] [--preset service|crud|scope] [--kind SCOPE_KIND] [--parent PARENT_KIND] [--authority local|external]")
		}
		return err
	}
	var deps, preset, scopeKind, parentKind, authority string
	f, err := c.flags("module add", rest, func(f *flag.FlagSet) {
		f.StringVar(&deps, "depends", "", "comma-separated registered dependencies")
		f.StringVar(&preset, "preset", "", "module generation preset: service, crud, or scope")
		f.StringVar(&scopeKind, "kind", "", "custom scope kind for --preset scope (e.g. harbor.project)")
		f.StringVar(&parentKind, "parent", "tenant", "parent scope kind for --preset scope (default tenant)")
		f.StringVar(&authority, "authority", "local", "authority mode for --preset scope: local or external")
	})
	if err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	preset = strings.TrimSpace(strings.ToLower(preset))
	if preset != "" && preset != "service" && preset != "crud" && preset != "scope" {
		return fmt.Errorf("unsupported preset %q: only %q, %q, or %q is supported; no files changed", preset, "service", "crud", "scope")
	}
	authority = strings.TrimSpace(strings.ToLower(authority))
	if authority == "" {
		authority = "local"
	}
	if authority != "local" && authority != "external" {
		return fmt.Errorf("unsupported --authority %q: only %q or %q is supported; no files changed", authority, "local", "external")
	}
	if preset != "scope" && strings.TrimSpace(scopeKind) != "" {
		return errors.New("--kind is only supported with --preset scope")
	}
	if preset != "scope" && authority != "local" {
		return errors.New("--authority is only supported with --preset scope")
	}
	unlock, err := acquireProjectModuleLock(c.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()
	p, err := c.project()
	if err != nil {
		return err
	}
	if _, ok := p.Modules[name]; ok {
		return errors.New("module already registered")
	}
	previousRegistry, err := registryBytes(p)
	if err != nil {
		return err
	}
	registryPath := filepath.Join(c.Dir, "modules", "registry.go")
	info, err := os.Lstat(registryPath)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("regular module registry required")
	}
	currentRegistry, err := os.ReadFile(registryPath)
	if err != nil || string(currentRegistry) != string(previousRegistry) {
		return errors.New("module registry was edited; existing files preserved")
	}
	dependencies := []string{}
	if strings.TrimSpace(deps) != "" {
		for _, dependency := range strings.Split(deps, ",") {
			dependencies = append(dependencies, strings.TrimSpace(dependency))
		}
	}
	if err = validatePresetDependencies(p, name, dependencies); err != nil {
		return err
	}
	p.Modules[name] = dependencies
	if err = validateModules(p.Modules); err != nil {
		return fmt.Errorf("%w; valid candidates: %s", err, strings.Join(validModuleCandidates(p, name), ", "))
	}
	if err = c.safeDirectory("modules"); err != nil {
		return err
	}
	target := filepath.Join(c.Dir, "modules", name)
	if _, err = os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return errors.New("module directory already exists")
	}

	previousRegistry, err = os.ReadFile(registryPath)
	if err != nil {
		return errors.New("module registry changed; existing files preserved")
	}
	previousProject, err := os.ReadFile(filepath.Join(c.Dir, "pangolin.json"))
	if err != nil {
		return errors.New("pangolin.json changed; existing files preserved")
	}

	stage, err := os.MkdirTemp(c.Dir, ".pangolin-module-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if preset == "scope" {
		if authority == "external" {
			err = c.writeExternalScopeModule(filepath.Join(stage, "module"), name, p, scopeKind, parentKind)
		} else {
			err = c.writeScopeModule(filepath.Join(stage, "module"), name, p, scopeKind, parentKind)
		}
	} else {
		err = c.writePresetModule(stage, name, preset, p, dependencies)
	}
	if err != nil {
		return err
	}

	temporaryRegistry, err := registryBytes(p)
	if err != nil {
		return err
	}
	if err = writeFile(filepath.Join(stage, "registry.go"), temporaryRegistry); err != nil {
		return err
	}
	if err = writeFile(filepath.Join(stage, "pangolin.json"), jsonBytes(p)); err != nil {
		return err
	}
	if err = c.commitStagedModule(target, stage, registryPath, filepath.Join(c.Dir, "pangolin.json"), previousRegistry, previousProject); err != nil {
		return fmt.Errorf("module generation failed: %w", err)
	}
	fmt.Fprintln(c.Out, "Generated", name, "preset", func() string {
		if preset == "" {
			return "skeleton"
		}
		return preset
	}())
	return nil
}
func (c CLI) createMigration(args []string) error {
	name, rest, err := splitName(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(c.Out, "migrate create NAME --module MODULE")
		}
		return err
	}
	var owner string
	f, err := c.flags("migrate create", rest, func(f *flag.FlagSet) { f.StringVar(&owner, "module", "", "registered module") })
	if err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	p, err := c.project()
	if err != nil {
		return err
	}
	if _, ok := p.Modules[owner]; !ok || !namePattern.MatchString(owner) {
		return errors.New("registered --module required")
	}
	if err = c.safeDirectory(filepath.Join("modules", owner, "migrations")); err != nil {
		return err
	}
	dir := filepath.Join(c.Dir, "modules", owner, "migrations")
	if err = os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if existing, ok := migrationEntryName(entry.Name()); ok && existing == name {
			return errors.New("migration already exists")
		}
	}
	// A project-wide monotonic sequence keeps module files globally unique.
	maximum, err := maxProjectModuleMigrationVersion(c.Dir)
	if err != nil {
		return err
	}
	return exclusive(filepath.Join(dir, fmt.Sprintf("%d_%s.sql", maximum+1, name)), []byte("-- +goose Up\n-- Add forward-only SQL, owner constraints, grants and FORCE RLS here.\n\n-- +goose Down\nSELECT 1;\n"))
}

func maxProjectModuleMigrationVersion(projectDir string) (int64, error) {
	var maximum int64 = 5000000
	modulesDir := filepath.Join(projectDir, "modules")
	mods, err := os.ReadDir(modulesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return maximum, nil
		}
		return 0, err
	}
	for _, mod := range mods {
		if !mod.IsDir() {
			continue
		}
		migDir := filepath.Join(modulesDir, mod.Name(), "migrations")
		entries, err := os.ReadDir(migDir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return 0, err
		}
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".sql" {
				continue
			}
			var n int64
			if _, scanErr := fmt.Sscanf(entry.Name(), "%d_", &n); scanErr == nil && n > maximum {
				maximum = n
			}
		}
	}
	return maximum, nil
}

func migrationEntryName(filename string) (string, bool) {
	if !strings.HasSuffix(filename, ".sql") {
		return "", false
	}
	trimmed := strings.TrimSuffix(filename, ".sql")
	idx := strings.IndexByte(trimmed, '_')
	if idx <= 0 {
		return "", false
	}
	for i := 0; i < idx; i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return "", false
		}
	}
	return trimmed[idx+1:], true
}

func isWindowsDrivePath(s string) bool {
	if len(s) < 3 {
		return false
	}
	c := s[0]
	return ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

func trimSQLitePrefix(dsn string) string {
	lower := strings.ToLower(dsn)
	if strings.HasPrefix(lower, "sqlite3://") {
		return dsn[len("sqlite3://"):]
	}
	if strings.HasPrefix(lower, "sqlite://") {
		return dsn[len("sqlite://"):]
	}
	return dsn
}

func normalizeMySQLDSN(dsn string) string {
	lower := strings.ToLower(dsn)
	if !strings.HasPrefix(lower, "mysql://") {
		return dsn
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return strings.TrimPrefix(dsn, "mysql://")
	}
	var b strings.Builder
	if u.User != nil {
		b.WriteString(u.User.String())
		b.WriteByte('@')
	}
	b.WriteString("tcp(")
	b.WriteString(u.Host)
	b.WriteString(")")
	if u.Path != "" {
		b.WriteString(u.Path)
	} else {
		b.WriteByte('/')
	}
	if u.RawQuery != "" {
		b.WriteByte('?')
		b.WriteString(u.RawQuery)
	}
	return b.String()
}

func scaffoldSQLSpec(dsn string) (driverName, openDSN, versionTable string) {
	trimmed := strings.TrimSpace(dsn)
	lower := strings.ToLower(trimmed)
	driverHint := strings.ToLower(strings.TrimSpace(os.Getenv("PANGOLIN_MIGRATION_DRIVER")))
	if driverHint == "" {
		driverHint = strings.ToLower(strings.TrimSpace(os.Getenv("PANGOLIN_DATABASE_DRIVER")))
	}
	switch driverHint {
	case "postgres", "postgresql", "pgx":
		return "pgx", trimmed, "pangolin.goose_db_version"
	case "mysql":
		return "mysql", normalizeMySQLDSN(trimmed), "pangolin_goose_db_version"
	case "sqlite", "sqlite3":
		return "sqlite", trimSQLitePrefix(trimmed), "pangolin_goose_db_version"
	}
	switch {
	case strings.HasPrefix(lower, "postgres://"), strings.HasPrefix(lower, "postgresql://"):
		return "pgx", trimmed, "pangolin.goose_db_version"
	case strings.HasPrefix(lower, "mysql://"), strings.Contains(lower, "@tcp("), strings.Contains(lower, "@unix("):
		return "mysql", normalizeMySQLDSN(trimmed), "pangolin_goose_db_version"
	case strings.HasPrefix(lower, "sqlite://"), strings.HasPrefix(lower, "sqlite3://"),
		strings.HasPrefix(lower, "file:"), lower == ":memory:",
		strings.HasSuffix(lower, ".db"), strings.HasSuffix(lower, ".sqlite"), strings.HasSuffix(lower, ".sqlite3"),
		strings.HasPrefix(trimmed, "/"), strings.HasPrefix(trimmed, "./"), strings.HasPrefix(trimmed, "../"),
		strings.HasPrefix(trimmed, `.\`), strings.HasPrefix(trimmed, `..\`),
		isWindowsDrivePath(trimmed):
		return "sqlite", trimSQLitePrefix(trimmed), "pangolin_goose_db_version"
	default:
		if info, err := os.Stat(trimmed); err == nil && !info.IsDir() {
			return "sqlite", trimmed, "pangolin_goose_db_version"
		}
		return "pgx", trimmed, "pangolin.goose_db_version"
	}
}

var openScaffoldSQL = func(dsn string) (*sql.DB, error) {
	driverName, openDSN, _ := scaffoldSQLSpec(dsn)
	return sql.Open(driverName, openDSN)
}

func (c CLI) status(ctx context.Context, args []string) error {
	f, err := c.flags("migrate status", args, func(*flag.FlagSet) {})
	if err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if _, err = c.project(); err != nil {
		return err
	}
	dsn := os.Getenv("PANGOLIN_MIGRATION_DSN")
	if dsn == "" {
		return errors.New("PANGOLIN_MIGRATION_DSN required")
	}
	db, err := openScaffoldSQL(dsn)
	if err != nil {
		return commandError{"invalid migration connection", err}
	}
	defer db.Close()
	_, _, table := scaffoldSQLSpec(dsn)
	rows, err := db.QueryContext(ctx, "SELECT version_id,is_applied FROM "+table+" ORDER BY id")
	if err != nil {
		return commandError{"migration status unavailable; apply deployment migrations first", err}
	}
	defer rows.Close()
	for rows.Next() {
		var version int64
		var rawApplied any
		if err = rows.Scan(&version, &rawApplied); err != nil {
			return err
		}
		applied, err := dbport.ParseBool(rawApplied)
		if err != nil {
			return err
		}
		fmt.Fprintf(c.Out, "%d applied=%t\n", version, applied)
	}
	return rows.Err()
}
func (c CLI) doctor(ctx context.Context, args []string) error {
	var live bool
	f, err := c.flags("doctor", args, func(f *flag.FlagSet) {
		f.BoolVar(&live, "live", false, "check Compose, database, migration ledger and API readiness")
	})
	if err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	_, err = c.doctorStatic(ctx)
	if err != nil {
		return err
	}
	if live {
		if err = c.doctorLive(ctx); err != nil {
			return errors.New("doctor --live completed with failures")
		}
		fmt.Fprintln(c.Out, "[PASS] doctor --live")
		return nil
	}
	fmt.Fprintln(c.Out, "[SKIP] database, requires --live")
	fmt.Fprintln(c.Out, "[SKIP] migrations, requires --live")
	return nil
}
func (c CLI) openapi(args []string) error {
	f, err := c.flags("generate openapi", args, func(*flag.FlagSet) {})
	if err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	p, err := c.project()
	if err != nil {
		return err
	}
	raw, err := fs.ReadFile(assets, "assets/"+p.Profile+"/openapi.json.tmpl")
	if err != nil {
		return err
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return errors.New("invalid OpenAPI template")
	}
	target := filepath.Join(c.Dir, "openapi.json")
	previous, err := os.ReadFile(target)
	if err == nil {
		if string(previous) == string(raw) {
			return nil
		}
		return errors.New("openapi.json differs; existing file preserved")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return exclusive(target, raw)
}
