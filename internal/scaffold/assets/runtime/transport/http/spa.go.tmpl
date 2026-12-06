package http

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// ErrInvalidSPAConfig indicates missing FS or unreadable index file in SPAConfig.
var ErrInvalidSPAConfig = errors.New("HTTP_INVALID_SPA_CONFIG")

// SPAConfig configures an embedded Single-Page Application handler built on
// io/fs.FS (such as *kernel/vfs.Overlay or embed.FS).
type SPAConfig struct {
	// FS is the static asset filesystem (required).
	FS fs.FS
	// IndexFile is the SPA entry HTML file relative to FS root (default "index.html").
	IndexFile string
	// APIPrefixes lists URL path prefixes (e.g. "/api/", "/v1/", "/livez") that
	// must NEVER fall back to IndexFile and instead return 404 Not Found.
	APIPrefixes []string
	// ImmutablePrefixes lists URL path prefixes served with immutable caching
	// (default []string{"/assets/"}). Missing files under these prefixes return
	// 404 instead of falling back to IndexFile.
	ImmutablePrefixes []string
	// IsHashedAsset overrides content-hash asset detection. When nil, a file is
	// treated as immutable if it resides under ImmutablePrefixes or its filename
	// includes an 8+ hex content hash segment (e.g. app.a1b2c3d4.js or app-a1b2c3d4.css).
	IsHashedAsset func(cleanPath string) bool
	// ImmutableCacheControl sets Cache-Control for content-hashed assets
	// (default "public, max-age=31536000, immutable").
	ImmutableCacheControl string
	// StaticCacheControl sets Cache-Control for non-hashed static files
	// (default "public, max-age=3600").
	StaticCacheControl string
	// IndexCacheControl sets Cache-Control for IndexFile and all History API
	// fallback routes (default "no-cache").
	IndexCacheControl string
}

// SPAHandler serves embedded static assets with History API fallback,
// immutable caching for content-hashed bundles, and no-cache for index.html.
type SPAHandler struct {
	fsys                  fs.FS
	indexFile             string
	apiPrefixes           []string
	immutablePrefixes     []string
	isHashedAsset         func(string) bool
	immutableCacheControl string
	staticCacheControl    string
	indexCacheControl     string
}

// NewSPAHandler validates cfg (verifying that IndexFile exists and is a regular
// file in cfg.FS) and returns an immutable SPAHandler.
func NewSPAHandler(cfg SPAConfig) (*SPAHandler, error) {
	if isNilInterface(cfg.FS) {
		return nil, fmt.Errorf("%w: nil FS", ErrInvalidSPAConfig)
	}
	if strings.ContainsAny(cfg.IndexFile, "\\\x00") {
		return nil, fmt.Errorf("%w: invalid index file %q", ErrInvalidSPAConfig, cfg.IndexFile)
	}
	indexFile := strings.TrimPrefix(strings.TrimSpace(cfg.IndexFile), "/")
	if indexFile == "" {
		indexFile = "index.html"
	}
	if !fs.ValidPath(indexFile) {
		return nil, fmt.Errorf("%w: invalid index file %q", ErrInvalidSPAConfig, cfg.IndexFile)
	}
	info, err := fs.Stat(cfg.FS, indexFile)
	if err != nil || info.IsDir() {
		return nil, fmt.Errorf("%w: index file %q must exist as a regular file", ErrInvalidSPAConfig, indexFile)
	}
	apiPrefixes, err := normalizeSPAPrefixes(cfg.APIPrefixes)
	if err != nil {
		return nil, err
	}
	rawImmutable := cfg.ImmutablePrefixes
	if rawImmutable == nil {
		rawImmutable = []string{"/assets/"}
	}
	immutablePrefixes, err := normalizeSPAPrefixes(rawImmutable)
	if err != nil {
		return nil, err
	}
	immCache := cfg.ImmutableCacheControl
	if immCache == "" {
		immCache = "public, max-age=31536000, immutable"
	}
	staticCache := cfg.StaticCacheControl
	if staticCache == "" {
		staticCache = "public, max-age=3600"
	}
	indexCache := cfg.IndexCacheControl
	if indexCache == "" {
		indexCache = "no-cache"
	}
	h := &SPAHandler{
		fsys:                  cfg.FS,
		indexFile:             indexFile,
		apiPrefixes:           apiPrefixes,
		immutablePrefixes:     immutablePrefixes,
		immutableCacheControl: immCache,
		staticCacheControl:    staticCache,
		indexCacheControl:     indexCache,
	}
	if cfg.IsHashedAsset != nil {
		h.isHashedAsset = cfg.IsHashedAsset
	} else {
		h.isHashedAsset = h.defaultIsHashedAsset
	}
	return h, nil
}

func normalizeSPAPrefixes(prefixes []string) ([]string, error) {
	out := make([]string, 0, len(prefixes))
	for _, raw := range prefixes {
		if strings.ContainsAny(raw, "\\\x00") {
			return nil, fmt.Errorf("%w: invalid prefix %q", ErrInvalidSPAConfig, raw)
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if hasTraversalSegment(trimmed) {
			return nil, fmt.Errorf("%w: invalid prefix %q", ErrInvalidSPAConfig, raw)
		}
		hasTrailing := strings.HasSuffix(trimmed, "/")
		cleaned := path.Clean("/" + trimmed)
		if cleaned == "/" {
			return nil, fmt.Errorf("%w: prefix %q cannot be root", ErrInvalidSPAConfig, raw)
		}
		if hasTrailing {
			cleaned += "/"
		}
		out = append(out, cleaned)
	}
	return out, nil
}

// ServeHTTP serves static files from FS or falls back to IndexFile for SPA routes.
func (h *SPAHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h == nil || isNilInterface(h.fsys) || r == nil || r.URL == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	rawPath := r.URL.Path
	if strings.Contains(rawPath, "\x00") || strings.Contains(rawPath, "\\") || hasTraversalSegment(rawPath) {
		http.NotFound(w, r)
		return
	}
	cleanURL := path.Clean("/" + rawPath)

	// API / framework routes never fall back to index.html.
	for _, prefix := range h.apiPrefixes {
		if matchesPrefix(cleanURL, prefix) {
			http.NotFound(w, r)
			return
		}
	}

	rel := strings.TrimPrefix(cleanURL, "/")
	if rel == "" || rel == h.indexFile {
		h.serveFile(w, r, h.indexFile, h.indexCacheControl, "text/html; charset=utf-8")
		return
	}

	if fs.ValidPath(rel) {
		if info, err := fs.Stat(h.fsys, rel); err == nil && !info.IsDir() {
			cacheControl := h.staticCacheControl
			if h.isHashedAsset(cleanURL) {
				cacheControl = h.immutableCacheControl
			}
			h.serveFile(w, r, rel, cacheControl, "")
			return
		}
	}

	// Missing files under immutable asset prefixes return 404 (not HTML).
	for _, prefix := range h.immutablePrefixes {
		if matchesPrefix(cleanURL, prefix) {
			http.NotFound(w, r)
			return
		}
	}

	// History API fallback to index.html with no-cache.
	h.serveFile(w, r, h.indexFile, h.indexCacheControl, "text/html; charset=utf-8")
}

func (h *SPAHandler) serveFile(w http.ResponseWriter, r *http.Request, rel, cacheControl, forcedContentType string) {
	data, err := fs.ReadFile(h.fsys, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("ETag", etag)
	if forcedContentType != "" {
		w.Header().Set("Content-Type", forcedContentType)
	} else if ct := mime.TypeByExtension(path.Ext(rel)); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", http.DetectContentType(data))
	}
	if match := strings.TrimSpace(r.Header.Get("If-None-Match")); match != "" && match == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func (h *SPAHandler) defaultIsHashedAsset(cleanURL string) bool {
	for _, prefix := range h.immutablePrefixes {
		if matchesPrefix(cleanURL, prefix) {
			return true
		}
	}
	base := path.Base(cleanURL)
	ext := path.Ext(base)
	if ext == "" || ext == ".html" {
		return false
	}
	stem := strings.TrimSuffix(base, ext)
	for _, sep := range []string{".", "-"} {
		if idx := strings.LastIndex(stem, sep); idx >= 0 {
			candidate := stem[idx+1:]
			if isHexHashSegment(candidate) {
				return true
			}
		}
	}
	return false
}

func isHexHashSegment(s string) bool {
	if len(s) < 8 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func matchesPrefix(cleanURL, prefix string) bool {
	if prefix == "" {
		return false
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(cleanURL, prefix) || cleanURL+"/" == prefix
	}
	return cleanURL == prefix || strings.HasPrefix(cleanURL, prefix+"/")
}

func hasTraversalSegment(rawPath string) bool {
	for _, seg := range strings.Split(rawPath, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}
