/*********************************************************************
* Copyright (c) Intel Corporation 2026
* SPDX-License-Identifier: Apache-2.0
**********************************************************************/

-- Domain suffixes are now stored in lowercase. Of the rows of a tenant that share a
-- suffix apart from case, only one is lowercased, and none when a lowercase one exists.
UPDATE domains
SET domain_suffix = LOWER(TRIM(domain_suffix))
WHERE domain_suffix <> LOWER(TRIM(domain_suffix))
  AND NOT EXISTS (
    SELECT 1
    FROM domains other
    WHERE other.tenant_id = domains.tenant_id
      AND other.name <> domains.name
      AND LOWER(TRIM(other.domain_suffix)) = LOWER(TRIM(domains.domain_suffix))
      AND (other.domain_suffix = LOWER(TRIM(other.domain_suffix)) OR other.name < domains.name)
  );
