/*********************************************************************
* Copyright (c) Intel Corporation 2026
* SPDX-License-Identifier: Apache-2.0
**********************************************************************/

CREATE TABLE IF NOT EXISTS proxyconfigs(
  proxy_config_name TEXT,
  address TEXT NOT NULL,
  info_format INTEGER NOT NULL,
  port INTEGER NOT NULL,
  network_dns_suffix TEXT,
  creation_date TEXT, -- TIMESTAMP as TEXT
  tenant_id TEXT NOT NULL,
  CONSTRAINT address_port_tenant_id UNIQUE (address, port, tenant_id),
  PRIMARY KEY (proxy_config_name, tenant_id)
);

CREATE TABLE IF NOT EXISTS profiles_proxyconfigs(
  proxy_config_name TEXT,
  profile_name TEXT,
  priority INTEGER,
  creation_date TEXT, -- TIMESTAMP as TEXT
  created_by TEXT,
  tenant_id TEXT NOT NULL,
  FOREIGN KEY (proxy_config_name, tenant_id) REFERENCES proxyconfigs(proxy_config_name, tenant_id),
  FOREIGN KEY (profile_name, tenant_id) REFERENCES profiles(profile_name, tenant_id),
  PRIMARY KEY (proxy_config_name, profile_name, priority, tenant_id)
);
