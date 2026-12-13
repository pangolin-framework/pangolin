-- +goose Up
-- A consumer may atomically schedule the next job while holding its Inbox row
-- under the worker role. Binding columns remain immutable after insertion.
GRANT INSERT(id,tenant_id,scope_kind,scope_id,document,fingerprint,due_at,deadline,created_at)
 ON pangolin_jobs.jobs TO pangolin_worker;
-- +goose Down
REVOKE INSERT ON pangolin_jobs.jobs FROM pangolin_worker;
