export const poolFacts = [
  "Every tenant uses exactly one pool, and several tenants can share one. Without a pool of its own, it uses the standard pool.",
  "When a tenant changes its pool, new files go to the new one right away. The others follow in the background and stay available.",
  "A pool of its own needs deduplication within each tenant.",
  "A pool can be removed once it has no storage and no tenants. The standard pool always stays.",
]
