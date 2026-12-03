-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_deviceauth;

CREATE TABLE IF NOT EXISTS pangolin_deviceauth.registrations (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  device_name text NOT NULL,
  public_key_b64 text NOT NULL,
  fingerprint text NOT NULL,
  confirm_code text NOT NULL DEFAULT '',
  approval_url text NOT NULL,
  status text NOT NULL CHECK (status IN ('pending', 'approved', 'rejected')),
  device_id text NOT NULL DEFAULT '',
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS pangolin_deviceauth.devices (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  owner_kind text NOT NULL,
  owner_id text NOT NULL,
  name text NOT NULL,
  public_key_b64 text NOT NULL,
  fingerprint text NOT NULL,
  revoked boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_deviceauth_devices_owner
  ON pangolin_deviceauth.devices (tenant_id, scope_kind, scope_id, owner_kind, owner_id);

CREATE TABLE IF NOT EXISTS pangolin_deviceauth.challenges (
  id text PRIMARY KEY,
  device_id text NOT NULL,
  nonce text NOT NULL,
  expires_at timestamptz NOT NULL,
  used boolean NOT NULL DEFAULT false,
  FOREIGN KEY (device_id) REFERENCES pangolin_deviceauth.devices (id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS pangolin_deviceauth.request_nonces (
  device_id text NOT NULL,
  nonce text NOT NULL,
  expires_at timestamptz NOT NULL,
  PRIMARY KEY (device_id, nonce),
  FOREIGN KEY (device_id) REFERENCES pangolin_deviceauth.devices (id) ON DELETE CASCADE
);

GRANT USAGE ON SCHEMA pangolin_deviceauth TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON
  pangolin_deviceauth.registrations,
  pangolin_deviceauth.devices,
  pangolin_deviceauth.challenges,
  pangolin_deviceauth.request_nonces
TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
