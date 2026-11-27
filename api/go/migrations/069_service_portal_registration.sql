-- Domains are explicitly approved by staff; never infer customer ownership from a signup.
CREATE TABLE IF NOT EXISTS go_service_portal_domain (
 id bigserial PRIMARY KEY,
 domain varchar(253) NOT NULL UNIQUE CHECK(domain=lower(domain)),
 site_id bigint NOT NULL REFERENCES clients_site(id) ON DELETE RESTRICT,
 enabled boolean NOT NULL DEFAULT true,
 microsoft_tenant_id uuid,
 version bigint NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS go_service_portal_registration (
 digest text PRIMARY KEY,
 email varchar(254) NOT NULL UNIQUE,
 name varchar(200) NOT NULL DEFAULT '',
 domain_id bigint NOT NULL REFERENCES go_service_portal_domain(id) ON DELETE CASCADE,
 domain_version bigint NOT NULL,
 client_id bigint NOT NULL REFERENCES clients_client(id) ON DELETE CASCADE,
 microsoft_tenant_id uuid,
 microsoft_oid uuid,
 browser_digest text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 CHECK((microsoft_tenant_id IS NULL)=(microsoft_oid IS NULL))
);
CREATE INDEX IF NOT EXISTS go_service_portal_registration_expiry ON go_service_portal_registration(expires_at);
CREATE TABLE IF NOT EXISTS go_service_portal_identity (
 tenant_id uuid NOT NULL,
 object_id uuid NOT NULL,
 contact_id bigint NOT NULL UNIQUE REFERENCES go_service_contact(id) ON DELETE CASCADE,
 PRIMARY KEY(tenant_id,object_id)
);
CREATE TABLE IF NOT EXISTS go_service_portal_oidc (
 digest text PRIMARY KEY,
 browser_digest text NOT NULL,
 email varchar(254) NOT NULL,
 domain_id bigint NOT NULL REFERENCES go_service_portal_domain(id) ON DELETE CASCADE,
 domain_version bigint NOT NULL,
 client_id bigint NOT NULL REFERENCES clients_client(id) ON DELETE CASCADE,
 app_id uuid NOT NULL,
 tenant_id uuid NOT NULL,
 nonce text NOT NULL,
 verifier text NOT NULL,
 expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS go_service_portal_oidc_expiry ON go_service_portal_oidc(expires_at);
