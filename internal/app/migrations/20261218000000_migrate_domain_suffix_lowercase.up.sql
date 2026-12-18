/*********************************************************************
* Copyright (c) Intel Corporation 2026
* SPDX-License-Identifier: Apache-2.0
**********************************************************************/

-- Domain suffixes are now stored in lowercase. A row is left as it is when its
-- lowercase form already exists for the tenant.
UPDATE domains
SET domain_suffix = LOWER(TRIM(domain_suffix))
WHERE domain_suffix <> LOWER(TRIM(domain_suffix))
  AND NOT EXISTS (
    SELECT 1
    FROM domains other
    WHERE other.tenant_id = domains.tenant_id
      AND other.domain_suffix = LOWER(TRIM(domains.domain_suffix))
  );
