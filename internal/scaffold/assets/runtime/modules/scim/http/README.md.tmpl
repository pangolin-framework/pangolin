# `modules/scim/http`

RFC 7644 HTTP adapter mounting `/scim/v2/{ServiceProviderConfig,Schemas,ResourceTypes,Users,Users/{id},Groups,Groups/{id}}` with `application/scim+json`, mandatory `scim.provision` permission authorization, optional rate limiting, 1 MiB body limit, UOW wrapping, and `transport/http.AdminSecurityHeadersConfig()`.

Configure the handler with a UOW manager covering the provisioning stores. Service failures propagate to the transaction. The handler writes the success status and body only after the manager returns successfully.

For Users and Groups, PUT, PATCH and DELETE pass the request’s `If-Match` values to the service. A stale tag returns 412. A uniqueness conflict returns 409. Run `go test ./modules/scim/http`.
