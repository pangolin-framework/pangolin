# Authentication cache invalidation

Identity and API Key delete epochs after commit. If deletion fails, Guard rotates the epoch. If both operations fail for a key, Guard queues it (up to a bounded cap of 4096 keys) and bypasses the cache. Once cache writes recover, `BypassOrRecover` single-flight deletes or rotates every queued epoch key and resumes cached reads automatically. Exceeding the pending key cap permanently bypasses the cache for that instance to bound memory usage. Other instances always validate cached grants against the authoritative store.
