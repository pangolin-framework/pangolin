// Package staticfiles provides a standalone, stdlib-only HTTP static asset
// middleware built on io/fs.FS. It plugs directly into net/http chains and
// transport/http.Application (returning func(http.Handler) http.Handler) and
// requires no modules, DI, UOW, SPA handler, or router.
package staticfiles

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"reflect"
	"strings"
	"sync"
	"time"
)

// DefaultMaxFileBytes is the default bounded read limit (10 MiB) for mutable,
// development, or non-seekable static files.
const DefaultMaxFileBytes int64 = 10 << 20

const (
	defaultCacheControl   = "no-cache"
	immutableCacheControl = "public, max-age=31536000, immutable"
)

// ErrInvalidConfig reports invalid staticfiles middleware configuration.
var ErrInvalidConfig = errors.New("STATICFILES_INVALID_CONFIG")

// Settings holds pure value configuration suitable for binding with
// kernel/options.Add. Use Settings.Config(fsys) to construct a runtime Config.
type Settings struct {
	Prefix                string
	MaxFileBytes          int64
	DefaultCacheControl   string
	ImmutableCacheControl string
	ImmutablePrefixes     []string
	Immutable             bool
	DevMode               bool
}

// DefaultSettings returns conservative defaults (root prefix "/", no-cache,
// 10 MiB mutable read cap, immutable disabled).
func DefaultSettings() Settings {
	return Settings{
		Prefix:                "/",
		MaxFileBytes:          DefaultMaxFileBytes,
		DefaultCacheControl:   defaultCacheControl,
		ImmutableCacheControl: immutableCacheControl,
	}
}

// Clone returns an isolated copy of s with slices defensively duplicated.
func (s Settings) Clone() Settings {
	if s.ImmutablePrefixes != nil {
		s.ImmutablePrefixes = append([]string(nil), s.ImmutablePrefixes...)
	}
	return s
}

// Validate checks prefix syntax, numeric bounds, immutable prefixes, and
// header value safety without opening any filesystem.
func (s Settings) Validate() error {
	if _, err := normalizePrefix(s.Prefix); err != nil {
		return err
	}
	if s.MaxFileBytes < 0 {
		return fmt.Errorf("%w: MaxFileBytes must not be negative", ErrInvalidConfig)
	}
	if hasCRLF(s.DefaultCacheControl) || hasCRLF(s.ImmutableCacheControl) {
		return fmt.Errorf("%w: Cache-Control value contains CR/LF", ErrInvalidConfig)
	}
	for _, p := range s.ImmutablePrefixes {
		if strings.TrimSpace(p) == "" || strings.ContainsAny(p, "\\\x00?#%\r\n") || hasTraversalSegment(p) {
			return fmt.Errorf("%w: invalid immutable prefix %q", ErrInvalidConfig, p)
		}
	}
	return nil
}

// Config converts pure Settings plus an explicit public fs.FS into a Config.
func (s Settings) Config(fsys fs.FS) Config {
	cloned := s.Clone()
	return Config{
		FS:                    fsys,
		Prefix:                cloned.Prefix,
		MaxFileBytes:          cloned.MaxFileBytes,
		DefaultCacheControl:   cloned.DefaultCacheControl,
		ImmutableCacheControl: cloned.ImmutableCacheControl,
		ImmutablePrefixes:     cloned.ImmutablePrefixes,
		Immutable:             cloned.Immutable,
		DevMode:               cloned.DevMode,
	}
}

// Config configures New. FS is required; Prefix defaults to "/".
type Config struct {
	FS                    fs.FS
	Prefix                string
	MaxFileBytes          int64
	DefaultCacheControl   string
	ImmutableCacheControl string
	ImmutablePrefixes     []string
	Immutable             bool
	DevMode               bool
	// IsImmutableAsset optionally overrides immutable detection relative to
	// the stripped FS path (ignored when DevMode is true or Immutable is false).
	IsImmutableAsset func(relPath string) bool
	// SelectRepresentation optionally chooses a precompressed variant already
	// present in FS (for example "app.js.gz", "gzip", true). When ok is true,
	// Content-Encoding is set and Vary merges "Accept-Encoding".
	SelectRepresentation func(r *http.Request, relPath string) (variantPath string, contentEncoding string, ok bool)
}

type handler struct {
	fsys                  fs.FS
	prefix                string // always starts and ends with "/"
	maxFileBytes          int64
	defaultCacheControl   string
	immutableCacheControl string
	immutablePrefixes     []string
	immutable             bool
	devMode               bool
	isImmutable           func(string) bool
	selectRepresentation  func(*http.Request, string) (string, string, bool)

	etagMu sync.RWMutex
	etags  map[string]string // key: variantPath + "\x00" + contentEncoding
}

// New validates cfg and returns a middleware func(http.Handler) http.Handler
// that serves regular files from cfg.FS and delegates non-matching prefixes,
// non-GET/HEAD methods, directories, and missing files to next exactly once.
func New(cfg Config) (func(http.Handler) http.Handler, error) {
	if isNilInterface(cfg.FS) {
		return nil, fmt.Errorf("%w: FS is required", ErrInvalidConfig)
	}
	prefix, err := normalizePrefix(cfg.Prefix)
	if err != nil {
		return nil, err
	}
	if cfg.MaxFileBytes < 0 {
		return nil, fmt.Errorf("%w: MaxFileBytes must not be negative", ErrInvalidConfig)
	}
	if hasCRLF(cfg.DefaultCacheControl) || hasCRLF(cfg.ImmutableCacheControl) {
		return nil, fmt.Errorf("%w: Cache-Control value contains CR/LF", ErrInvalidConfig)
	}
	immPrefixes := make([]string, 0, len(cfg.ImmutablePrefixes))
	for _, raw := range cfg.ImmutablePrefixes {
		if strings.TrimSpace(raw) == "" || strings.ContainsAny(raw, "\\\x00?#%\r\n") || hasTraversalSegment(raw) {
			return nil, fmt.Errorf("%w: invalid immutable prefix %q", ErrInvalidConfig, raw)
		}
		clean := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(raw)), "/")
		if strings.HasSuffix(strings.TrimSpace(raw), "/") && clean != "" {
			clean += "/"
		}
		if clean == "" {
			return nil, fmt.Errorf("%w: immutable prefix cannot be root", ErrInvalidConfig)
		}
		immPrefixes = append(immPrefixes, clean)
	}

	maxBytes := cfg.MaxFileBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxFileBytes
	}
	defCC := cfg.DefaultCacheControl
	if defCC == "" {
		defCC = defaultCacheControl
	}
	immCC := cfg.ImmutableCacheControl
	if immCC == "" {
		immCC = immutableCacheControl
	}
	// DevMode forcibly disables immutable caching and ETag memoization.
	effectiveImmutable := cfg.Immutable && !cfg.DevMode

	h := &handler{
		fsys:                  cfg.FS,
		prefix:                prefix,
		maxFileBytes:          maxBytes,
		defaultCacheControl:   defCC,
		immutableCacheControl: immCC,
		immutablePrefixes:     immPrefixes,
		immutable:             effectiveImmutable,
		devMode:               cfg.DevMode,
		isImmutable:           cfg.IsImmutableAsset,
		selectRepresentation:  cfg.SelectRepresentation,
		etags:                 map[string]string{},
	}

	return func(next http.Handler) http.Handler {
		if isNilInterface(next) {
			next = http.NotFoundHandler()
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.serve(w, r, next)
		})
	}, nil
}

func (h *handler) serve(w http.ResponseWriter, r *http.Request, next http.Handler) {
	if r == nil || r.URL == nil {
		next.ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		next.ServeHTTP(w, r)
		return
	}
	urlPath := r.URL.Path
	// Bare prefix without trailing slash (e.g. "/s" for "/s/") passes through.
	if h.prefix != "/" {
		if !strings.HasPrefix(urlPath, h.prefix) {
			next.ServeHTTP(w, r)
			return
		}
	} else if !strings.HasPrefix(urlPath, "/") {
		http.NotFound(w, r)
		return
	}

	// Compare EscapedPath before ServeMux cleans anything.
	escaped := r.URL.EscapedPath()
	escapedRel, ok := strings.CutPrefix(escaped, h.prefix)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if escapedRel == "" {
		// Bare prefix ("/" or "/s/") is a directory, not a file.
		next.ServeHTTP(w, r)
		return
	}
	if hasEncodedTraversalOrSeparator(escapedRel) {
		http.NotFound(w, r)
		return
	}

	rel := strings.TrimPrefix(urlPath, h.prefix)
	if rel == "" {
		next.ServeHTTP(w, r)
		return
	}
	if !validateCandidatePath(rel) {
		http.NotFound(w, r)
		return
	}
	if strings.HasSuffix(rel, "/") {
		next.ServeHTTP(w, r)
		return
	}
	if !fs.ValidPath(rel) {
		http.NotFound(w, r)
		return
	}

	openPath := rel
	contentEncoding := ""
	if h.selectRepresentation != nil {
		if variant, enc, selected := h.selectRepresentation(r, rel); selected {
			if !validateCandidatePath(variant) || strings.HasSuffix(variant, "/") || !fs.ValidPath(variant) {
				http.NotFound(w, r)
				return
			}
			if !isValidEncodingToken(enc) {
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
			openPath = variant
			contentEncoding = enc
		}
	}

	file, err := h.fsys.Open(openPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			next.ServeHTTP(w, r)
			return
		}
		if isSafeNotFoundOpenError(err) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		if errors.Is(err, fs.ErrNotExist) {
			next.ServeHTTP(w, r)
			return
		}
		if isSafeNotFoundOpenError(err) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if info.IsDir() {
		_ = file.Close()
		next.ServeHTTP(w, r)
		return
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		http.NotFound(w, r)
		return
	}

	var (
		content io.ReadSeeker
		etag    string
	)
	if h.immutable {
		if rs, seekable := file.(io.ReadSeeker); seekable {
			defer func() { _ = file.Close() }()
			computed, hashErr := h.immutableETag(openPath, contentEncoding, rs)
			if hashErr != nil {
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
			if _, seekErr := rs.Seek(0, io.SeekStart); seekErr != nil {
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
			content = rs
			etag = computed
		}
	}
	if content == nil {
		data, readErr := io.ReadAll(io.LimitReader(file, h.maxFileBytes+1))
		_ = file.Close()
		if readErr != nil || int64(len(data)) > h.maxFileBytes {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		sum := sha256.Sum256(data)
		etag = formatETag(hex.EncodeToString(sum[:]), contentEncoding)
		content = bytes.NewReader(data)
	}

	hdr := w.Header()
	if hdr.Get("X-Content-Type-Options") == "" {
		hdr.Set("X-Content-Type-Options", "nosniff")
	}
	ct := mime.TypeByExtension(path.Ext(rel))
	if ct == "" {
		ct = "application/octet-stream"
	}
	hdr.Set("Content-Type", ct)
	hdr.Set("ETag", etag)
	if h.selectRepresentation != nil {
		mergeVaryAcceptEncoding(hdr)
	}
	if contentEncoding != "" {
		hdr.Set("Content-Encoding", contentEncoding)
	}

	effectiveW := w
	if hasNoStore(hdr.Values("Cache-Control")) {
		// Preserve strict outer Cache-Control: no-store (and related headers)
		// even if Go 1.27 http.ServeContent triggers serveError on HTTP 416.
		effectiveW = &preserveStrictCacheWriter{
			ResponseWriter: w,
			cacheControl:   append([]string(nil), hdr.Values("Cache-Control")...),
			pragma:         append([]string(nil), hdr.Values("Pragma")...),
			noSniff:        hdr.Get("X-Content-Type-Options"),
		}
	} else if h.assetIsImmutable(rel) {
		hdr.Set("Cache-Control", h.immutableCacheControl)
	} else {
		hdr.Set("Cache-Control", h.defaultCacheControl)
	}

	http.ServeContent(effectiveW, r, path.Base(rel), time.Time{}, content)
}

func (h *handler) immutableETag(openPath, contentEncoding string, rs io.ReadSeeker) (string, error) {
	key := openPath + "\x00" + contentEncoding
	h.etagMu.RLock()
	cached, ok := h.etags[key]
	h.etagMu.RUnlock()
	if ok {
		return cached, nil
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, rs); err != nil {
		return "", err
	}
	tag := formatETag(hex.EncodeToString(digest.Sum(nil)), contentEncoding)
	h.etagMu.Lock()
	h.etags[key] = tag
	h.etagMu.Unlock()
	return tag, nil
}

func formatETag(hexDigest, contentEncoding string) string {
	if contentEncoding != "" {
		return `"` + hexDigest + `-` + contentEncoding + `"`
	}
	return `"` + hexDigest + `"`
}

func (h *handler) assetIsImmutable(rel string) bool {
	if !h.immutable {
		return false
	}
	if h.isImmutable != nil {
		return h.isImmutable(rel)
	}
	if len(h.immutablePrefixes) == 0 {
		return true
	}
	for _, p := range h.immutablePrefixes {
		if strings.HasSuffix(p, "/") {
			if strings.HasPrefix(rel, p) {
				return true
			}
		} else if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return false
}

// preserveStrictCacheWriter restores outer strict Cache-Control: no-store
// headers if net/http.ServeContent deletes them inside serveError (e.g. 416).
type preserveStrictCacheWriter struct {
	http.ResponseWriter
	cacheControl []string
	pragma       []string
	noSniff      string
}

func (w *preserveStrictCacheWriter) WriteHeader(code int) {
	h := w.Header()
	if len(w.cacheControl) > 0 && !hasNoStore(h.Values("Cache-Control")) {
		h.Del("Cache-Control")
		for _, v := range w.cacheControl {
			h.Add("Cache-Control", v)
		}
	}
	if len(w.pragma) > 0 && h.Get("Pragma") == "" {
		for _, v := range w.pragma {
			h.Add("Pragma", v)
		}
	}
	if w.noSniff != "" && h.Get("X-Content-Type-Options") == "" {
		h.Set("X-Content-Type-Options", w.noSniff)
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *preserveStrictCacheWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func normalizePrefix(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "/", nil
	}
	if raw != strings.TrimSpace(raw) {
		return "", fmt.Errorf("%w: prefix must not contain leading/trailing whitespace", ErrInvalidConfig)
	}
	if !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("%w: prefix must start with '/'", ErrInvalidConfig)
	}
	if strings.ContainsAny(raw, "\\\x00?#% \t\r\n:") {
		return "", fmt.Errorf("%w: prefix contains forbidden characters", ErrInvalidConfig)
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return "", fmt.Errorf("%w: prefix contains control character", ErrInvalidConfig)
		}
	}
	if strings.Contains(raw, "//") {
		return "", fmt.Errorf("%w: prefix must not contain empty segments", ErrInvalidConfig)
	}
	if hasTraversalSegment(raw) {
		return "", fmt.Errorf("%w: prefix must not contain dot segments", ErrInvalidConfig)
	}
	if raw == "/" {
		return "/", nil
	}
	if !strings.HasSuffix(raw, "/") {
		return raw + "/", nil
	}
	return raw, nil
}

func hasEncodedTraversalOrSeparator(escapedRel string) bool {
	low := strings.ToLower(escapedRel)
	for _, seq := range []string{"%2f", "%5c", "%00", "%2e", "%25"} {
		if strings.Contains(low, seq) {
			return true
		}
	}
	return false
}

func validateCandidatePath(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") {
		return false
	}
	if strings.ContainsAny(rel, "\\\x00:%") || strings.Contains(rel, "//") {
		return false
	}
	for i := 0; i < len(rel); i++ {
		if rel[i] < 0x20 || rel[i] == 0x7f {
			return false
		}
	}
	trimmed := strings.TrimSuffix(rel, "/")
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		if strings.HasPrefix(seg, ".") {
			return false
		}
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return false
		}
		if isWindowsReservedName(seg) {
			return false
		}
	}
	return true
}

func isWindowsReservedName(seg string) bool {
	base, _, _ := strings.Cut(seg, ".")
	upper := strings.ToUpper(base)
	switch upper {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) {
		d := upper[3]
		return d >= '0' && d <= '9'
	}
	return false
}

func hasTraversalSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func hasCRLF(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func hasNoStore(values []string) bool {
	for _, val := range values {
		for _, tok := range strings.Split(val, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "no-store") {
				return true
			}
		}
	}
	return false
}

func mergeVaryAcceptEncoding(hdr http.Header) {
	for _, existing := range hdr.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "*" || strings.EqualFold(trimmed, "Accept-Encoding") {
				return
			}
		}
	}
	if cur := strings.TrimSpace(hdr.Get("Vary")); cur == "" {
		hdr.Set("Vary", "Accept-Encoding")
	} else {
		hdr.Set("Vary", cur+", Accept-Encoding")
	}
}

func isValidEncodingToken(enc string) bool {
	if enc == "" || hasCRLF(enc) {
		return false
	}
	for i := 0; i < len(enc); i++ {
		c := enc[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func isSafeNotFoundOpenError(err error) bool {
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrInvalid) || errors.Is(err, fs.ErrNotExist) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "escapes from parent") || strings.Contains(msg, "not a directory")
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
