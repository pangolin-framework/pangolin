-- +goose Up
ALTER TABLE `pangolin_sequence_sequences` CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
-- +goose Down
SELECT 1;
