# `modules/scim/http`

RFC 7644 HTTP adapter mounting `/scim/v2/{ServiceProviderConfig,Schemas,ResourceTypes,Users,Users/{id},Groups,Groups/{id}}` with `application/scim+json`, mandatory `scim.provision` permission authorization, optional rate limiting, 1 MiB body limit, UOW wrapping, and `transport/http.AdminSecurityHeadersConfig()`.

Configure the handler with a UOW manager covering the provisioning stores. Service failures propagate to the transaction. The handler writes the success status and body only after the manager returns successfully.

For Users and Groups, PUT, PATCH and DELETE pass the request’s `If-Match` values to the service. A stale tag on the target resource returns 412. A conflicting group update during user deletion returns 409 without a uniqueness error. Duplicate names return 409 with the uniqueness error. Run `go test ./modules/scim/http`.
