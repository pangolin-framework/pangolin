-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_decisions_stateful_subject_states (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  rule_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  subject_key VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  group_key VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  state VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  pending_since DATETIME(6) NULL,
  clear_since DATETIME(6) NULL,
  active_since DATETIME(6) NULL,
  last_observed_at DATETIME(6) NULL,
  last_event_time DATETIME(6) NULL,
  window_hits_json MEDIUMTEXT NOT NULL,
  due_at DATETIME(6) NULL,
  transition_seq BIGINT NOT NULL DEFAULT 0,
  last_decision_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  last_undetermined_code VARCHAR(64) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  last_evaluated_at DATETIME(6) NULL,
  version BIGINT NOT NULL DEFAULT 1,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, rule_id, subject_key),
  KEY idx_stf_subj_group_active (tenant_id, scope_kind, scope_id, rule_id, group_key, state),
  KEY idx_stf_subj_due (tenant_id, scope_kind, scope_id, due_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS pangolin_decisions_stateful_group_states (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  rule_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  group_key VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  state VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  clear_since DATETIME(6) NULL,
  active_count BIGINT NOT NULL DEFAULT 0,
  due_at DATETIME(6) NULL,
  transition_seq BIGINT NOT NULL DEFAULT 0,
  last_evaluated_at DATETIME(6) NULL,
  version BIGINT NOT NULL DEFAULT 1,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, rule_id, group_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
