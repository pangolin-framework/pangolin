package scaffold

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func (c CLI) runArchguardCheck(p Project) ([]archguard.Violation, error) {
	cfg := archguard.Config{
		RootDir:                    c.Dir,
		ModulePath:                 "example.com/" + p.Name,
		SkipDirs:                   []string{"framework"},
		AllowRawSQLDirs:            []string{"foundation", "internal/app", "internal/devidp"},
		EnforceModuleContracts:     true,
		EnforceClockDiscipline:     true,
		EnforceTestClockDiscipline: true,
		EnforceAppArchitecture:     true,
		EnforceZeroEscapeBudget:    true,
	}
	if p.Archguard != nil {
		cfg.AllowedExternalModules = append([]string(nil), p.Archguard.AllowedExternalModules...)
		if len(p.Archguard.AllowedDirectives) > 0 {
			cfg.AllowedDirectives = make(map[string][]string, len(p.Archguard.AllowedDirectives))
			for k, v := range p.Archguard.AllowedDirectives {
				cfg.AllowedDirectives[k] = append([]string(nil), v...)
			}
		}
	}
	vs, err := archguard.Check(cfg)
	if err != nil {
		return nil, err
	}
	vs = append(vs, archguard.CheckArchguardTestIntegrity(c.Dir)...)
	return vs, nil
}

func (c CLI) runAuthzDesignCheck(p Project) (archguard.AuthzDesignReport, error) {
	return archguard.CheckAuthzDesign(archguard.AuthzDesignConfig{
		RootDir:    c.Dir,
		ModulePath: "example.com/" + p.Name,
		SkipDirs:   []string{"framework"},
	})
}

func (c CLI) checkProject(args []string) error {
	var asJSON bool
	f, err := c.flags("check", args, func(f *flag.FlagSet) {
		f.BoolVar(&asJSON, "json", false, "emit violations as JSON")
	})
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(c.Out, "check [--json]")
		}
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	p, err := c.project()
	if err != nil {
		return err
	}
	vs, err := c.runArchguardCheck(p)
	if err != nil {
		return err
	}
	designReport, err := c.runAuthzDesignCheck(p)
	if err != nil {
		return err
	}
	advisories := designReport.Warnings
	strictAdvisories := p.Archguard != nil && p.Archguard.StrictAuthzDesign
	ok := len(vs) == 0 && (!strictAdvisories || len(advisories) == 0)

	if asJSON {
		payload := struct {
			OK         bool                           `json:"ok"`
			Violations []archguard.Violation          `json:"violations"`
			Advisories []archguard.AuthzDesignWarning `json:"advisories,omitempty"`
		}{
			OK:         ok,
			Violations: vs,
			Advisories: advisories,
		}
		raw, mErr := json.MarshalIndent(payload, "", "  ")
		if mErr != nil {
			return mErr
		}
		fmt.Fprintln(c.Out, string(raw))
	} else {
		if len(vs) == 0 {
			fmt.Fprintln(c.Out, "[PASS] archguard check")
		} else {
			for _, v := range vs {
				fmt.Fprintln(c.Out, v.String())
			}
		}
		for _, w := range advisories {
			fmt.Fprintln(c.Out, w.String())
		}
	}
	if len(vs) > 0 {
		rules := make([]string, 0, len(vs))
		for _, v := range vs {
			rules = append(rules, v.Rule)
		}
		return fmt.Errorf("archguard check failed (%d violation(s): %s)", len(vs), strings.Join(rules, ", "))
	}
	if strictAdvisories && len(advisories) > 0 {
		return fmt.Errorf("archguard strictAuthzDesign failed (%d advisory warning(s): %s)", len(advisories), archguard.RuleAuthzCustomScopeAuthorizeAdvisory)
	}
	return nil
}
