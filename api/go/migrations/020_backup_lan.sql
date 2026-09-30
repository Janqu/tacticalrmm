ALTER TABLE qdt_backup_destination ADD COLUMN lan_address text NOT NULL DEFAULT '';
ALTER TABLE qdt_backup_profile ADD COLUMN replica_mode text NOT NULL DEFAULT 'server' CHECK(replica_mode IN ('server','lan'));
ALTER TABLE qdt_backup_replica ADD COLUMN transfer_mode text NOT NULL DEFAULT 'server' CHECK(transfer_mode IN ('server','lan'));
ALTER TABLE qdt_backup_replica ADD COLUMN lan_address text NOT NULL DEFAULT '';
