ALTER TABLE accounts_role ADD COLUMN IF NOT EXISTS can_manage_usb boolean NOT NULL DEFAULT false;
