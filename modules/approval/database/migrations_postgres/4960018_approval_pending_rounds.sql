-- +goose Up
-- Old requests and all historical tasks were assigned round 1 by 4960014.
-- A return cancels pending tasks at the boundary. Keep earlier votes for
-- audit and move only the current assignment cohort to its own round.
CREATE TEMP TABLE pg_ap_return_boundary AS
SELECT r.id AS request_id, r.current_stage AS stage, MAX(t.acted_at) AS cutoff
FROM pangolin_approval.requests r JOIN pangolin_approval.tasks t ON t.request_id = r.id
WHERE r.status = 'pending' AND r.current_stage_round = 1
  AND t.stage_round = 1 AND t.state = 'cancelled'
GROUP BY r.id, r.current_stage;

UPDATE pangolin_approval.tasks
SET stage_round = 2
WHERE stage_round = 1 AND state <> 'cancelled'
  AND EXISTS (
    SELECT 1 FROM pg_ap_return_boundary b
    WHERE b.request_id = pangolin_approval.tasks.request_id AND b.stage = pangolin_approval.tasks.stage
      AND (pangolin_approval.tasks.state = 'pending' OR
           (pangolin_approval.tasks.created_at >= b.cutoff AND pangolin_approval.tasks.acted_at > b.cutoff))
  );
UPDATE pangolin_approval.requests SET current_stage_round = 2
WHERE id IN (SELECT request_id FROM pg_ap_return_boundary);
DROP TABLE pg_ap_return_boundary;

-- AddSigner previously left the original All threshold on the request.
UPDATE pangolin_approval.requests
SET quorum_required = (
  SELECT COUNT(*) FROM pangolin_approval.tasks t
  WHERE t.request_id = pangolin_approval.requests.id AND t.stage = pangolin_approval.requests.current_stage
    AND t.stage_round = pangolin_approval.requests.current_stage_round AND t.state <> 'cancelled'
)
WHERE status = 'pending' AND quorum_mode = 'all' AND EXISTS (
  SELECT 1 FROM pangolin_approval.tasks t
  WHERE t.request_id = pangolin_approval.requests.id AND t.stage = pangolin_approval.requests.current_stage
    AND t.stage_round = pangolin_approval.requests.current_stage_round AND t.state = 'pending'
);
-- +goose Down
SELECT 1;
