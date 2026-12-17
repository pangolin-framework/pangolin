-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_identity.username_policy (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  case_sensitive INTEGER NOT NULL CHECK (case_sensitive IN (0, 1)),
  generation BIGINT NOT NULL CHECK (generation > 0)
);

INSERT INTO pangolin_identity.username_policy (singleton, case_sensitive, generation)
SELECT 1, 0, 1 WHERE NOT EXISTS (SELECT 1 FROM pangolin_identity.username_policy);

GRANT SELECT ON pangolin_identity.username_policy TO pangolin_app, pangolin_worker;

-- +goose Down
-- Forward only. The policy must survive a binary rollback.
SELECT 1;
