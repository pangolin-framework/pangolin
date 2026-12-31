package scaffold

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/config/oskeyring"
)

const secretsHelpText = `Usage: pangolin secrets <command> [account] [options]

Commands:
  set <account>      Save or replace a secret (hidden TTY input or --stdin; never passed in argv)
  get <account>      Check whether a secret is configured (--reveal prints plaintext)
  remove <account>   Delete a secret (alias: delete)
  list               List configured account names (--map FILE checks mapping references)
  clear              Delete every secret for the resolved service

Options:
  --store <kind>     user-secrets (default) or oskeyring
  --service <name>   Override service name (defaults to pangolin.json name or go.mod module)
  --dir <path>       Override user-secrets base directory (user-secrets store only)
  --stdin            Read secret value from stdin (set command)
  --reveal           Print secret value to stdout (get command)
  --map <file>       Check mapping JSON/JSONC file status without printing values (list command)
`

func (c CLI) secrets(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprint(c.Out, secretsHelpText)
		return nil
	}
	sub := args[0]
	rest := args[1:]

	var (
		storeKind string
		service   string
		baseDir   string
		useStdin  bool
		reveal    bool
		mapFile   string
	)
	fs, pos, err := parseSecretsFlags(sub, rest, c.Out, func(f *flag.FlagSet) {
		f.StringVar(&storeKind, "store", "user-secrets", "secret store: user-secrets or oskeyring")
		f.StringVar(&service, "service", "", "explicit service name")
		f.StringVar(&baseDir, "dir", "", "override user-secrets base directory")
		f.BoolVar(&useStdin, "stdin", false, "read secret value from stdin")
		f.BoolVar(&reveal, "reveal", false, "print secret value for get")
		f.StringVar(&mapFile, "map", "", "secret mapping JSON/JSONC file for list")
	})
	_ = fs
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(c.Out, secretsHelpText)
		return flag.ErrHelp
	}
	if err != nil {
		return err
	}

	switch sub {
	case "set", "get", "remove", "delete", "list", "clear":
	default:
		return fmt.Errorf("unknown secrets command %q; use pangolin secrets --help", sub)
	}

	if storeKind != "user-secrets" && storeKind != "oskeyring" {
		return fmt.Errorf("unsupported secret store %q (expected user-secrets or oskeyring)", storeKind)
	}
	if storeKind == "oskeyring" && baseDir != "" {
		return errors.New("--dir is only supported with --store user-secrets")
	}

	startDir := c.Dir
	if startDir == "" {
		startDir = "."
	}
	resolvedService, err := resolveCLISecretService(service, startDir)
	if err != nil {
		return err
	}

	store, err := c.openSecretStore(storeKind, resolvedService, baseDir)
	if err != nil {
		return err
	}

	switch sub {
	case "set":
		if len(pos) == 0 {
			return errors.New("secrets set requires an account name")
		}
		if len(pos) > 1 {
			return errors.New("secrets set does not accept secret values in command-line arguments; use hidden input or --stdin")
		}
		mutable, ok := store.(config.MutableSecretStore)
		if !ok {
			return fmt.Errorf("secret store %q is read-only", storeKind)
		}
		value, err := c.readSecretValue(ctx, useStdin)
		if err != nil {
			return err
		}
		if err := mutable.Set(ctx, pos[0], value); err != nil {
			return err
		}
		fmt.Fprintf(c.Out, "Secret %q saved (%s, service %q).\n", pos[0], storeKind, resolvedService)
		return nil

	case "get":
		if len(pos) != 1 {
			return errors.New("secrets get requires exactly one account name")
		}
		value, err := store.Get(ctx, pos[0])
		if errors.Is(err, config.ErrSecretNotFound) {
			fmt.Fprintf(c.Out, "Secret %q is not configured.\n", pos[0])
			return nil
		}
		if err != nil {
			return err
		}
		if reveal {
			fmt.Fprintln(c.Out, value)
		} else {
			fmt.Fprintf(c.Out, "Secret %q is configured.\n", pos[0])
		}
		return nil

	case "remove", "delete":
		if len(pos) != 1 {
			return fmt.Errorf("secrets %s requires exactly one account name", sub)
		}
		mutable, ok := store.(config.MutableSecretStore)
		if !ok {
			return fmt.Errorf("secret store %q is read-only", storeKind)
		}
		deleted, err := mutable.Delete(ctx, pos[0])
		if err != nil {
			return err
		}
		if deleted {
			fmt.Fprintf(c.Out, "Secret %q removed.\n", pos[0])
		} else {
			fmt.Fprintf(c.Out, "Secret %q was not configured.\n", pos[0])
		}
		return nil

	case "list":
		if len(pos) != 0 {
			return errors.New("secrets list does not accept positional arguments")
		}
		if mapFile != "" {
			resolvedMap := mapFile
			if !filepath.IsAbs(resolvedMap) {
				resolvedMap = filepath.Join(startDir, resolvedMap)
			}
			mapping, err := config.ParseSecretMapJSONFile(resolvedMap, config.SecretMapOptions{})
			if err != nil {
				return err
			}
			keys := make([]string, 0, len(mapping))
			for k := range mapping {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if len(keys) == 0 {
				fmt.Fprintln(c.Out, "No secret references found in mapping file.")
				return nil
			}
			for _, k := range keys {
				ref := mapping[k]
				_, err := store.Get(ctx, ref)
				switch {
				case err == nil:
					fmt.Fprintf(c.Out, "%s -> %s: configured\n", k, ref)
				case errors.Is(err, config.ErrSecretNotFound):
					fmt.Fprintf(c.Out, "%s -> %s: missing\n", k, ref)
				default:
					return err
				}
			}
			return nil
		}
		listable, ok := store.(config.ListableSecretStore)
		if !ok {
			return fmt.Errorf("secret store %q does not support listing; pass --map <file>", storeKind)
		}
		accounts, err := listable.List(ctx)
		if err != nil {
			return err
		}
		if len(accounts) == 0 {
			fmt.Fprintln(c.Out, "No secrets are configured for this service.")
			return nil
		}
		for _, acct := range accounts {
			fmt.Fprintln(c.Out, acct)
		}
		return nil

	case "clear":
		if len(pos) != 0 {
			return errors.New("secrets clear does not accept positional arguments")
		}
		mutable, ok := store.(config.MutableSecretStore)
		if !ok {
			return fmt.Errorf("secret store %q is read-only", storeKind)
		}
		if err := mutable.Clear(ctx); err != nil {
			return err
		}
		fmt.Fprintf(c.Out, "Cleared secrets (%s, service %q).\n", storeKind, resolvedService)
		return nil
	}
	return nil
}

func (c CLI) openSecretStore(storeKind, service, baseDir string) (config.SecretStore, error) {
	if c.SecretStoreFactory != nil {
		return c.SecretStoreFactory(storeKind, service, baseDir)
	}
	switch storeKind {
	case "user-secrets":
		return config.NewUserSecretsStore(config.UserSecretsOptions{Service: service, BaseDir: baseDir})
	case "oskeyring":
		return oskeyring.New(oskeyring.Options{Service: service})
	default:
		return nil, fmt.Errorf("unsupported secret store %q", storeKind)
	}
}

func (c CLI) readSecretValue(ctx context.Context, useStdin bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c.ReadSecret != nil && !useStdin {
		return c.ReadSecret(ctx)
	}
	in := c.In
	if in == nil {
		in = os.Stdin
	}
	if useStdin {
		return readSecretLine(in)
	}
	return readHiddenSecret(ctx, in, c.Err)
}

func readSecretLine(r io.Reader) (string, error) {
	br := bufio.NewReader(r)
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	line = strings.TrimSuffix(line, "\n")
	line = strings.TrimSuffix(line, "\r")
	return line, nil
}

// parseSecretsFlags allows flags and positional arguments in any order
// (for example `set db.pass --store oskeyring` or `set --store oskeyring db.pass`).
func parseSecretsFlags(sub string, args []string, out io.Writer, setup func(*flag.FlagSet)) (*flag.FlagSet, []string, error) {
	fs := flag.NewFlagSet("secrets "+sub, flag.ContinueOnError)
	fs.SetOutput(out)
	setup(fs)

	valueFlags := map[string]bool{
		"store":   true,
		"service": true,
		"dir":     true,
		"map":     true,
	}
	var (
		flagArgs []string
		posArgs  []string
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
			trimmed := strings.TrimLeft(arg, "-")
			name, _, hasEq := strings.Cut(trimmed, "=")
			if !hasEq && valueFlags[name] && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		posArgs = append(posArgs, arg)
	}
	if err := fs.Parse(flagArgs); err != nil {
		return fs, nil, err
	}
	return fs, posArgs, nil
}

// resolveCLISecretService resolves the service name for CLI commands only:
// explicit flag -> nearest pangolin.json "name" -> nearest go.mod "module".
func resolveCLISecretService(explicit, startDir string) (string, error) {
	if explicit != "" {
		if strings.TrimSpace(explicit) == "" {
			return "", errors.New("--service must not be blank")
		}
		return explicit, nil
	}
	abs, err := filepath.Abs(startDir)
	if err != nil {
		return "", err
	}
	cur := abs
	for {
		pjPath := filepath.Join(cur, "pangolin.json")
		if info, statErr := os.Lstat(pjPath); statErr == nil && info.Mode().IsRegular() {
			raw, readErr := os.ReadFile(pjPath)
			if readErr != nil {
				return "", readErr
			}
			var meta struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(raw, &meta) != nil {
				return "", fmt.Errorf("invalid pangolin.json at %s", pjPath)
			}
			if strings.TrimSpace(meta.Name) != "" {
				return strings.TrimSpace(meta.Name), nil
			}
		}
		modPath := filepath.Join(cur, "go.mod")
		if info, statErr := os.Lstat(modPath); statErr == nil && info.Mode().IsRegular() {
			raw, readErr := os.ReadFile(modPath)
			if readErr != nil {
				return "", readErr
			}
			for _, line := range strings.Split(string(raw), "\n") {
				line = strings.TrimSpace(line)
				if mod, ok := strings.CutPrefix(line, "module "); ok {
					mod = strings.TrimSpace(mod)
					if mod != "" {
						return mod, nil
					}
				}
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", errors.New("unable to determine secret service; pass --service <name> or run inside a project with pangolin.json or go.mod")
}
