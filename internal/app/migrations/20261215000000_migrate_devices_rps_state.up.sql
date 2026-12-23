/*********************************************************************
* Copyright (c) Intel Corporation 2026
* SPDX-License-Identifier: Apache-2.0
**********************************************************************/

ALTER TABLE devices ADD COLUMN pendingpassword TEXT;
ALTER TABLE devices ADD COLUMN pendingmebxpassword TEXT;
ALTER TABLE devices ADD COLUMN tlsissuedcert TEXT;
