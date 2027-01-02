# modules/mail/http

HTTP management endpoints for `modules/mail` wrapped with `transport/http.AdminSecurityHeadersConfig()` (`Cache-Control: no-store`), strict body caps, and `DisallowUnknownFields`:

- `GET /mail/settings` (`mail.settings.read`, password redacted)
- `PUT /mail/settings` (`mail.settings.write`)
- `POST /mail/test` (`mail.test.send`)
- `GET /mail/deliveries` (`mail.logs.read`, bounded offset/cursor paging)
- `GET /mail/deliveries/{id}` (`mail.logs.read`)
