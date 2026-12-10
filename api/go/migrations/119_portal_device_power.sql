-- Customer admins may reboot, shut down or wake devices from a shared floor plan
-- only when QDT grants it per contact. Off by default for every existing contact.
ALTER TABLE go_service_contact ADD COLUMN IF NOT EXISTS device_power boolean NOT NULL DEFAULT false;
