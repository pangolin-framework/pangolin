-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_decisions_cel_ruleset_versions (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  decision_name VARCHAR(150) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  version BIGINT NOT NULL,
  sha256 CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  spec_json MEDIUMTEXT NOT NULL,
  published TINYINT(1) NOT NULL DEFAULT 0,
  created_by VARCHAR(191) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  created_at DATETIME(6) NOT NULL,
  published_at DATETIME(6) NULL,
  PRIMARY KEY (tenant_id, decision_name, version),
  KEY idx_decisions_cel_published (tenant_id, decision_name, published)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS pangolin_decisions_cel_test_cases (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  decision_name VARCHAR(150) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  case_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  name VARCHAR(255) COLLATE utf8mb4_bin NOT NULL,
  input_json MEDIUMTEXT NOT NULL,
  expected_output_json MEDIUMTEXT NOT NULL,
  expect_undetermined_code VARCHAR(64) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id, decision_name, case_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
