-- +goose Up
CREATE TABLE pangolin_oidc_records (
    tenant_id varchar(128) NOT NULL,
    category varchar(24) NOT NULL,
    record_id varchar(128) NOT NULL,
    revision bigint NOT NULL,
    payload text NOT NULL,
    PRIMARY KEY (tenant_id, category, record_id)
);

-- +goose Down
DROP TABLE pangolin_oidc_records;
