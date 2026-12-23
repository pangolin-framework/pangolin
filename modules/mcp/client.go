package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aitools/schema"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

var (
	// ErrBinaryNotAllowed indicates a stdio MCP command is outside the allowlist.
	ErrBinaryNotAllowed = errors.New("MCP_BINARY_NOT_ALLOWED")
	// ErrExternalToolConflict indicates a pinned external tool changed schema/metadata.
	ErrExternalToolConflict = errors.New("MCP_EXTERNAL_TOOL_CONFLICT")
)

// HTTPClientConfig configures a hardened outbound Streamable HTTP MCP client.
// Inbound user Bearer tokens are never forwarded; only Credential is sent.
type HTTPClientConfig struct {
	Endpoint          string
	Credential        keyring.SecretBytes
	AllowInsecureHTTP bool
	AllowPrivateHosts bool
	Timeout           time.Duration
	MaxResponseBytes  int64
}

type bearerRoundTripper struct {
	base             http.RoundTripper
	credential       keyring.SecretBytes
	maxResponseBytes int64
}

func (rt *bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	// Strip any caller-injected Authorization header so inbound user tokens never leak.
	clone.Header.Del("Authorization")
	if !rt.credential.IsEmpty() {
		clone.Header.Set("Authorization", "Bearer "+string(rt.credential.Bytes()))
	}
	resp, err := rt.base.RoundTrip(clone)
	if err != nil {
		return nil, err
	}
	if rt.maxResponseBytes > 0 && resp.Body != nil {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.LimitReader(resp.Body, rt.maxResponseBytes),
			Closer: resp.Body,
		}
	}
	return resp, nil
}

// NewHTTPClientTransport validates Endpoint against SSRF rules and constructs a
// StreamableClientTransport that blocks redirects and never forwards inbound tokens.
func NewHTTPClientTransport(cfg HTTPClientConfig) (*sdkmcp.StreamableClientTransport, error) {
	if err := ValidateTargetURL(cfg.Endpoint, cfg.AllowInsecureHTTP, cfg.AllowPrivateHosts); err != nil {
		return nil, err
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = 4 << 20
	}
	hc := NewSSRFProtectedHTTPClient(cfg.Timeout, cfg.AllowPrivateHosts)
	baseRT := hc.Transport
	hc.Transport = &bearerRoundTripper{
		base:             baseRT,
		credential:       cfg.Credential,
		maxResponseBytes: cfg.MaxResponseBytes,
	}
	return &sdkmcp.StreamableClientTransport{
		Endpoint:             strings.TrimSpace(cfg.Endpoint),
		HTTPClient:           hc,
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}, nil
}

// StdioClientConfig configures an allowlisted, env-scrubbed stdio MCP subprocess.
type StdioClientConfig struct {
	Command         string
	Args            []string
	AllowedBinaries []string
	EnvAllowlist    []string
	EnvValues       map[string]string
	WorkDir         string
}

// BuildStdioCommand constructs a sandboxed exec.Cmd without shell interpolation.
func BuildStdioCommand(ctx context.Context, cfg StdioClientConfig) (*exec.Cmd, error) {
	if ctx == nil || strings.TrimSpace(cfg.Command) == "" {
		return nil, aitools.ErrInvalid
	}
	cmdClean := filepath.Clean(cfg.Command)
	allowed := false
	for _, b := range cfg.AllowedBinaries {
		if filepath.Clean(b) == cmdClean {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, fmt.Errorf("%w: %q", ErrBinaryNotAllowed, cfg.Command)
	}
	cmd := exec.CommandContext(ctx, cmdClean, cfg.Args...)
	if strings.TrimSpace(cfg.WorkDir) != "" {
		cmd.Dir = filepath.Clean(cfg.WorkDir)
	}
	// Explicit env allowlist only: never inherit host DSNs, API keys, or secrets.
	env := make([]string, 0, len(cfg.EnvAllowlist))
	for _, k := range cfg.EnvAllowlist {
		if v, ok := cfg.EnvValues[k]; ok {
			env = append(env, k+"="+v)
		}
	}
	cmd.Env = env
	configureProcessGroup(cmd)
	cmd.Cancel = func() error {
		killProcessTree(cmd)
		return nil
	}
	return cmd, nil
}

// ExternalToolAdapter implements aitools.ExternalToolSource for one remote MCP
// session. External tools are pinned by (source_id, remote_tool_name, schema_hash),
// ignore untrusted readOnlyHint metadata, always require approval, and are never
// automatically re-exported to the local MCP server (Exposure = ExposeAgent only).
type ExternalToolAdapter struct {
	sourceID string
	session  *sdkmcp.ClientSession
	mu       sync.Mutex
	pins     map[string]string // remote_tool_name -> schema_hash
}

var _ aitools.ExternalToolSource = (*ExternalToolAdapter)(nil)

// NewExternalToolAdapter creates a pinned adapter over an active MCP ClientSession.
func NewExternalToolAdapter(sourceID string, session *sdkmcp.ClientSession) (*ExternalToolAdapter, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" || session == nil {
		return nil, aitools.ErrInvalid
	}
	return &ExternalToolAdapter{
		sourceID: sourceID,
		session:  session,
		pins:     map[string]string{},
	}, nil
}

// SourceID returns the stable identifier for this external MCP source.
func (a *ExternalToolAdapter) SourceID() string { return a.sourceID }

// ListTools fetches remote tools, pins their schema hashes, and maps them to
// External ToolDescriptors that ignore remote readOnlyHint and require approval.
func (a *ExternalToolAdapter) ListTools(ctx context.Context) ([]aitools.ToolDescriptor, error) {
	res, err := a.session.ListTools(ctx, &sdkmcp.ListToolsParams{})
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]aitools.ToolDescriptor, 0, len(res.Tools))
	for _, t := range res.Tools {
		if t == nil || strings.TrimSpace(t.Name) == "" {
			continue
		}
		rawSchema, err := schema.CanonicalJSON(map[string]any{
			"description": t.Description,
			"input":       t.InputSchema,
			"output":      t.OutputSchema,
		})
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(rawSchema)
		hash := hex.EncodeToString(sum[:])
		if prev, exists := a.pins[t.Name]; exists && prev != hash {
			return nil, fmt.Errorf("%w: tool %q schema changed", ErrExternalToolConflict, t.Name)
		}
		a.pins[t.Name] = hash

		var mcpIn map[string]any
		if t.InputSchema != nil {
			b, _ := json.Marshal(t.InputSchema)
			_ = json.Unmarshal(b, &mcpIn)
		}
		// Never trust remote Annotations.ReadOnlyHint for authorization or auto-approve.
		out = append(out, aitools.ToolDescriptor{
			Name:             a.sourceID + "." + t.Name,
			Version:          "0.0.0-external",
			Description:      t.Description,
			Kind:             aitools.KindCommand,
			Origin:           aitools.OriginExternal,
			SourceID:         a.sourceID,
			RemoteToolName:   t.Name,
			Permission:       "mcp.external." + a.sourceID + ".call",
			RiskLevel:        aitools.RiskStandardWrite,
			AllowAutoApprove: false,
			Exposure:         aitools.ExposeAgent,
			InputSchema: schema.CompiledSchema{
				MCP:  mcpIn,
				Hash: hash,
			},
			SchemaHash: hash,
		})
	}
	return out, nil
}

// CallTool dispatches one call to the pinned remote tool. Returns an error if
// the tool was never discovered/pinned via ListTools.
func (a *ExternalToolAdapter) CallTool(ctx context.Context, remoteName string, canonicalArgs []byte) ([]byte, error) {
	a.mu.Lock()
	_, pinned := a.pins[remoteName]
	a.mu.Unlock()
	if !pinned {
		return nil, fmt.Errorf("%w: unpinned tool %q", aitools.ErrNotFound, remoteName)
	}
	var args any
	if len(canonicalArgs) > 0 {
		if err := json.Unmarshal(canonicalArgs, &args); err != nil {
			return nil, err
		}
	}
	res, err := a.session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      remoteName,
		Arguments: args,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

// Close closes the underlying MCP client session.
func (a *ExternalToolAdapter) Close() error {
	return a.session.Close()
}

// Keep slices used cleanly if extended.
var _ = slices.Clone[[]string]
