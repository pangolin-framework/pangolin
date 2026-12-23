-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_oidc;
CREATE TABLE pangolin_oidc.records (
    tenant_id varchar(128) NOT NULL,
    category varchar(24) NOT NULL,
    record_id varchar(128) NOT NULL,
    revision bigint NOT NULL,
    payload text NOT NULL,
    PRIMARY KEY (tenant_id, category, record_id)
);
ALTER TABLE pangolin_oidc.records ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_oidc.records FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON pangolin_oidc.records TO pangolin_app
    USING (tenant_id = current_setting('app.tenant_id',true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id',true));
GRANT USAGE ON SCHEMA pangolin_oidc TO pangolin_app;
GRANT SELECT,INSERT,UPDATE,DELETE ON pangolin_oidc.records TO pangolin_app;

-- +goose Down
DROP TABLE pangolin_oidc.records;
