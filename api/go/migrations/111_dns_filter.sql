CREATE TABLE go_dns_filter (
    id bigserial PRIMARY KEY,
    agent_id bigint UNIQUE REFERENCES agents_agent(id) ON DELETE CASCADE,
    site_id bigint UNIQUE REFERENCES clients_site(id) ON DELETE CASCADE,
    domains text NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    CHECK (num_nonnulls(agent_id,site_id)=1)
);
