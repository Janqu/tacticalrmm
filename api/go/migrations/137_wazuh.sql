-- Wazuh integration. A connector on the Wazuh manager pushes alerts and the
-- agent inventory over HTTPS and fetches queued commands; the RMM never holds
-- Wazuh API credentials and the manager needs no inbound port.

CREATE TABLE IF NOT EXISTS qdt_wazuh_connector (
  id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  token_digest text NOT NULL DEFAULT '',
  min_level smallint NOT NULL DEFAULT 7 CHECK (min_level BETWEEN 3 AND 15),
  manager_name text NOT NULL DEFAULT '',
  manager_version text NOT NULL DEFAULT '',
  connector_version text NOT NULL DEFAULT '',
  last_sync timestamptz,
  alerts_received bigint NOT NULL DEFAULT 0,
  alerts_unmapped bigint NOT NULL DEFAULT 0
);
INSERT INTO qdt_wazuh_connector(id) VALUES (1) ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS qdt_wazuh_agent (
  wazuh_id text PRIMARY KEY CHECK (wazuh_id ~ '^[0-9]{3,6}$'),
  name text NOT NULL,
  ip text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT '',
  version text NOT NULL DEFAULT '',
  os text NOT NULL DEFAULT '',
  groups text[] NOT NULL DEFAULT '{}',
  last_keepalive timestamptz,
  registered_at timestamptz,
  agent_id integer REFERENCES agents_agent(id) ON DELETE SET NULL,
  mapped_by text NOT NULL DEFAULT '' CHECK (mapped_by IN ('', 'hostname', 'label', 'manual')),
  seen_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS qdt_wazuh_agent_rmm ON qdt_wazuh_agent(agent_id) WHERE agent_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS qdt_wazuh_group (
  name text PRIMARY KEY,
  agents integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS qdt_wazuh_command (
  id bigserial PRIMARY KEY,
  op text NOT NULL CHECK (op IN ('assign_group', 'remove_group', 'restart', 'upgrade', 'delete')),
  wazuh_id text NOT NULL CHECK (wazuh_id ~ '^[0-9]{3,6}$'),
  arg text NOT NULL DEFAULT '',
  created_by varchar(150) NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  sent_at timestamptz,
  done_at timestamptz,
  ok boolean,
  result text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS qdt_wazuh_command_open ON qdt_wazuh_command(id) WHERE done_at IS NULL;
CREATE INDEX IF NOT EXISTS qdt_wazuh_command_agent ON qdt_wazuh_command(wazuh_id, id DESC);
