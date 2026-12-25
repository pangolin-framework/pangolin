# `transport/http/propagation/tokenexchange`

Zero-dependency RFC 8693 OAuth 2.0 Token Exchange `http.RoundTripper`.

## Security Properties

- Requires `https://` unless `AllowInsecureHTTP` is explicitly enabled.
- Disables HTTP redirects on token exchange requests.
- Keys in-memory cache entries by `SHA-256(subjectToken) + "\x00" + audience + "\x00" + sortedUniqueScopes` (never stores raw subject tokens as map keys).
- Coalesces concurrent exchanges for the same cache key using a built-in singleflight map.
- Strictly fail-closed: on missing subject token, non-200 status, malformed response, or transport error, never forwards the original subject token downstream.
- Redacts `subject_token` and `client_secret` from returned errors.
