# platform/ratelimit

Multi-dimensional layered rate limiting and three-dimensional atomic pre-deduction login brute-force throttling.

- **Algorithms**: Fixed Window, Weighted Sliding Window, Token Bucket, and Tenant-Timezone Calendar Day / Month Window (DST-safe).
- **Dimensions**: Global, Edition, Tenant, Organization, User, and Trusted Client IP (`transport/http.ClientFromContext`).
- **Login Brute-Force Defense**: Atomic pre-deduction across `(account, source)`, `source`, and `account` with capped exponential backoff and familiar-source exemption so legitimate users on known devices are not locked out by distributed attacks.
- **Backends**: In-process `MemoryStore` / `MemoryLoginThrottleStore` and Redis Lua scripts in `platform/cache/redis`.
