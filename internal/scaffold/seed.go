package scaffold

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

// seed implements `pangolin seed [--tenant ID] [--module NAME] [--dry-run]`.
func (c CLI) seed(ctx context.Context, args []string) error {
	var tenant, modFilter string
	var dryRun bool
	f, err := c.flags("seed", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tenant, "tenant", "", "target tenant ID (comma-separated for multiple tenants; empty runs host/default)")
		fs.StringVar(&modFilter, "module", "", "restrict seeding to a single module name")
		fs.BoolVar(&dryRun, "dry-run", false, "print the Module DAG seed execution plan without mutating data")
	})
	if err != nil {
		return err
	}
	if f.NArg() != 0 {
		return commandError{message: "seed takes no positional arguments; use --tenant, --module, or --dry-run"}
	}

	proj, err := c.readProject()
	if err != nil {
		return fmt.Errorf("seed requires a panGOlin project (pangolin.json): %w", err)
	}

	order, err := projectModuleOrder(proj)
	if err != nil {
		return fmt.Errorf("resolve module DAG for seed: %w", err)
	}
	if modFilter != "" {
		found := false
		for _, m := range order {
			if m == modFilter {
				found = true
				break
			}
		}
		if !found {
			return commandError{message: fmt.Sprintf("module %q is not registered in pangolin.json (available: %s)", modFilter, strings.Join(order, ", "))}
		}
		order = []string{modFilter}
	}

	tenants := parseTenantList(tenant)
	if dryRun {
		fmt.Fprintf(c.Out, "seed plan (dry-run) for project %s\n", proj.Name)
		fmt.Fprintf(c.Out, "targets: %s\n", strings.Join(tenants, ", "))
		fmt.Fprintf(c.Out, "module order: %s\n", strings.Join(order, " -> "))
		return nil
	}

	seedEntry := filepath.Join(c.Dir, "cmd", "seed")
	if info, statErr := os.Stat(seedEntry); statErr != nil || !info.IsDir() {
		return commandError{
			message: fmt.Sprintf("missing seed entrypoint %s; create cmd/seed using persistence/seed.Runner or re-run with --dry-run to inspect module order (%s)", filepath.ToSlash(seedEntry), strings.Join(order, " -> ")),
		}
	}

	cmdArgs := []string{"run", "./cmd/seed"}
	if tenant != "" {
		cmdArgs = append(cmdArgs, "--tenant", tenant)
	}
	if modFilter != "" {
		cmdArgs = append(cmdArgs, "--module", modFilter)
	}
	runner := c.Command
	if runner == nil {
		runner = func(runCtx context.Context, name string, a ...string) ([]byte, error) {
			cmd := exec.CommandContext(runCtx, name, a...)
			cmd.Dir = c.Dir
			return cmd.CombinedOutput()
		}
	}
	out, err := runner(ctx, "go", cmdArgs...)
	if len(out) > 0 {
		_, _ = c.Out.Write(out)
	}
	if err != nil {
		return fmt.Errorf("seed execution failed: %w", err)
	}
	return nil
}

func (c CLI) readProject() (Project, error) {
	data, err := os.ReadFile(filepath.Join(c.Dir, "pangolin.json"))
	if err != nil {
		return Project{}, err
	}
	var p Project
	if err := json.Unmarshal(data, &p); err != nil {
		return Project{}, err
	}
	if p.Name == "" {
		return Project{}, errors.New("invalid pangolin.json: missing project name")
	}
	return p, nil
}

func projectModuleOrder(p Project) ([]string, error) {
	reg := module.NewRegistry()
	names := make([]string, 0, len(p.Modules))
	for name := range p.Modules {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		deps := make([]module.Dependency, 0, len(p.Modules[name]))
		for _, dep := range p.Modules[name] {
			deps = append(deps, module.Dependency{Name: dep, VersionConstraint: "=" + Version})
		}
		if err := reg.Register(module.Module{
			Name:      name,
			Version:   Version,
			DependsOn: deps,
		}); err != nil {
			return nil, err
		}
	}
	plan, err := reg.Plan()
	if err != nil {
		return nil, err
	}
	order := make([]string, len(plan.Ordered))
	for i, m := range plan.Ordered {
		order[i] = m.Name
	}
	return order, nil
}

func parseTenantList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{"host"}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return []string{"host"}
	}
	return out
}
