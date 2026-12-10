-- Existing rows are populated by the resumable inventory backfill at startup.
ALTER TABLE devices ADD COLUMN skutype TEXT;
ALTER TABLE devices ADD COLUMN os TEXT;
ALTER TABLE devices ADD COLUMN fwversion TEXT;
ALTER TABLE devices ADD COLUMN fwversionsort TEXT;
ALTER TABLE devices ADD COLUMN activationtype TEXT;
ALTER TABLE devices ADD COLUMN lmsinstalled BOOLEAN;
ALTER TABLE devices ADD COLUMN sorthostname TEXT;
ALTER TABLE devices ADD COLUMN sortfriendlyname TEXT;
ALTER TABLE devices ADD COLUMN sortmpsinstance TEXT;
ALTER TABLE devices ADD COLUMN sortmpsusername TEXT;
ALTER TABLE devices ADD COLUMN sortdnssuffix TEXT;

-- Console replaces the collation comments with COLLATE "C" on PostgreSQL.
CREATE INDEX devices_skutype_idx ON devices (tenantid, skutype /* inventory sort collation */, guid /* inventory sort collation */);
CREATE INDEX devices_fwversionsort_idx ON devices (tenantid, fwversionsort /* inventory sort collation */, guid /* inventory sort collation */);
CREATE INDEX devices_activationtype_idx ON devices (tenantid, activationtype /* inventory sort collation */, guid /* inventory sort collation */);

-- Completed rows leave this index as their inventory is backfilled.
CREATE INDEX devices_inventory_pending_idx ON devices (skutype) WHERE skutype IS NULL;
