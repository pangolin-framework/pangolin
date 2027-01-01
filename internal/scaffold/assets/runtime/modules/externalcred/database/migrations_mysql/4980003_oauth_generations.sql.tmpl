-- +goose Up
-- No FK to connections or accounts. A tombstone must outlive deletion.
CREATE TABLE IF NOT EXISTS pangolin_externalcred_oauth_generations (
  tenant_id VARCHAR(128) NOT NULL,
  subject_kind VARCHAR(32) NOT NULL,
  subject_id VARCHAR(128) NOT NULL,
  generation BIGINT NOT NULL CHECK (generation >= 0),
  PRIMARY KEY (tenant_id, subject_kind, subject_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
SELECT 1;
