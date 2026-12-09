CREATE TABLE IF NOT EXISTS go_ids_allowlist (
    id bigserial PRIMARY KEY,
    agent_id bigint REFERENCES agents_agent(id) ON DELETE CASCADE,
    site_id bigint REFERENCES clients_site(id) ON DELETE CASCADE,
    ip inet NOT NULL,
    CHECK (num_nonnulls(agent_id, site_id) = 1),
    CHECK (masklen(ip) = CASE family(ip) WHEN 4 THEN 32 ELSE 128 END),
    UNIQUE (agent_id, ip),
    UNIQUE (site_id, ip)
);
