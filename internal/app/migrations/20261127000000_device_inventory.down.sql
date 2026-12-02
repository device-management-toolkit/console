DROP INDEX devices_inventory_pending_idx;
DROP INDEX devices_skutype_idx;
DROP INDEX devices_fwversionsort_idx;
DROP INDEX devices_activationtype_idx;

ALTER TABLE devices DROP COLUMN sortdnssuffix;
ALTER TABLE devices DROP COLUMN sortmpsusername;
ALTER TABLE devices DROP COLUMN sortmpsinstance;
ALTER TABLE devices DROP COLUMN sortfriendlyname;
ALTER TABLE devices DROP COLUMN sorthostname;
ALTER TABLE devices DROP COLUMN lmsinstalled;
ALTER TABLE devices DROP COLUMN activationtype;
ALTER TABLE devices DROP COLUMN fwversionsort;
ALTER TABLE devices DROP COLUMN fwversion;
ALTER TABLE devices DROP COLUMN os;
ALTER TABLE devices DROP COLUMN skutype;
