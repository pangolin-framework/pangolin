-- +goose Up
-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS sharelink_deployment ON pangolin_sharelink.links';
  EXECUTE format('CREATE POLICY sharelink_deployment ON pangolin_sharelink.links TO %I USING (true) WITH CHECK (true)', current_user);
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION pangolin_sharelink.get_by_token_hash(p_token_hash text)
RETURNS SETOF pangolin_sharelink.links
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pangolin_sharelink
AS $$
  SELECT *
  FROM pangolin_sharelink.links
  WHERE p_token_hash IS NOT NULL
    AND p_token_hash <> ''
    AND token_hash = p_token_hash
  LIMIT 1;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION pangolin_sharelink.consume_use(p_id text, p_now timestamptz)
RETURNS TABLE (
  consumed boolean,
  id text,
  tenant_id text,
  scope_kind text,
  scope_id text,
  created_by text,
  resource_type text,
  resource_id text,
  allowed_actions_json text,
  token_hash text,
  allow_anonymous boolean,
  max_uses bigint,
  used_count bigint,
  expires_at timestamptz,
  revoked_at timestamptz,
  created_at timestamptz
)
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pangolin_sharelink
AS $$
DECLARE
  v_aff integer;
BEGIN
  UPDATE pangolin_sharelink.links l
  SET used_count = l.used_count + 1
  WHERE l.id = p_id
    AND l.revoked_at IS NULL
    AND (l.expires_at IS NULL OR l.expires_at > p_now)
    AND (l.max_uses = 0 OR l.used_count < l.max_uses);
  GET DIAGNOSTICS v_aff = ROW_COUNT;

  RETURN QUERY
    SELECT (v_aff > 0), l.id, l.tenant_id, l.scope_kind, l.scope_id, l.created_by,
           l.resource_type, l.resource_id, l.allowed_actions_json, l.token_hash,
           l.allow_anonymous, l.max_uses, l.used_count, l.expires_at, l.revoked_at, l.created_at
    FROM pangolin_sharelink.links l
    WHERE l.id = p_id;
END;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION pangolin_sharelink.get_by_token_hash(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION pangolin_sharelink.get_by_token_hash(text) TO pangolin_app, pangolin_worker;
REVOKE ALL ON FUNCTION pangolin_sharelink.consume_use(text, timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION pangolin_sharelink.consume_use(text, timestamptz) TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
