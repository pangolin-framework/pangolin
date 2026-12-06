-- +goose Up
ALTER TABLE `pangolin_security_keyring_keys`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
-- +goose Down
SELECT 1;
