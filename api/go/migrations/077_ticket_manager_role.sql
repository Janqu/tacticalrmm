ALTER TABLE accounts_role
    ADD COLUMN IF NOT EXISTS can_manage_tickets boolean NOT NULL DEFAULT false;

DO $$
DECLARE
    permission_columns text;
    permission_values text;
BEGIN
    IF EXISTS (SELECT 1 FROM accounts_role WHERE name = 'Ticketverwaltung') THEN
        RETURN;
    END IF;

    SELECT string_agg(quote_ident(column_name), ', ' ORDER BY ordinal_position),
           string_agg('false', ', ' ORDER BY ordinal_position)
      INTO permission_columns, permission_values
      FROM information_schema.columns
     WHERE table_schema = current_schema() AND table_name = 'accounts_role'
       AND data_type = 'boolean' AND column_name <> 'can_manage_tickets';

    EXECUTE format(
        'INSERT INTO %I.accounts_role (name, created_by, created_time, can_manage_tickets, %s) VALUES (%L, %L, now(), true, %s)',
        current_schema(), permission_columns, 'Ticketverwaltung', 'migration:077', permission_values
    );
END $$;
