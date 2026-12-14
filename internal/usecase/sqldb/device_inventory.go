package sqldb

func (repo *DeviceRepo) deviceLower(expression string) string {
	if repo.IsEmbedded {
		return "dmt_lower(" + expression + ")"
	}

	return "lower(" + expression + ")"
}

func (repo *DeviceRepo) deviceInventoryCTE(source string, versionSort, sku bool) string {
	document := "CASE WHEN json_valid(deviceinfo) THEN deviceinfo ELSE '{}' END"
	if !repo.IsEmbedded {
		document = "CASE WHEN pg_input_is_valid(deviceinfo, 'jsonb') THEN deviceinfo::jsonb ELSE '{}'::jsonb END"
	}

	text := func(field string) string {
		if repo.IsEmbedded {
			return "CASE WHEN json_type(list_info, '$." + field + "') = 'text' THEN json_extract(list_info, '$." + field + "') ELSE '' END"
		}

		return "CASE WHEN jsonb_typeof(list_info -> '" + field + "') = 'string' THEN list_info ->> '" + field + "' ELSE '' END"
	}
	lms := "CASE json_type(list_info, '$.lmsInstalled') WHEN 'true' THEN true WHEN 'false' THEN false END"
	digits := "raw_sku <> '' AND raw_sku NOT GLOB '*[^0-9]*'"
	binary := " COLLATE BINARY"

	if !repo.IsEmbedded {
		lms = "CASE WHEN jsonb_typeof(list_info -> 'lmsInstalled') = 'boolean' THEN (list_info ->> 'lmsInstalled')::boolean END"
		digits = "raw_sku <> '' AND raw_sku !~ '[^0-9]'"
		binary = ` COLLATE "C"`
	}

	mode := repo.deviceLower("trim(" + text("currentMode") + ")")
	os := "CASE WHEN trim(" + text("osDistro") + ") = '' THEN " + text("osName") + " ELSE " + text("osDistro") + " END"

	cte := `WITH RECURSIVE list_source AS (` + source + `),
	list_json AS (SELECT list_source.*, ` + document + ` AS list_info FROM list_source),
	list_fields AS (SELECT list_json.*, ` + text("fwSku") + ` AS raw_sku,
		` + repo.deviceLower(text("fwVersion")) + ` AS list_version,
		` + repo.deviceLower(os) + ` AS list_os, ` + lms + ` AS list_lms,
		CASE WHEN ` + mode + ` IN ('admin', 'admin control mode', 'acm') THEN 'acm'
		WHEN ` + mode + ` IN ('client', 'client control mode', 'ccm') THEN 'ccm'
		WHEN ` + mode + ` IN ('', 'not activated', 'pre-provisioning state') THEN 'notactivated'
		ELSE ` + mode + ` END AS list_mode FROM list_json)`
	if sku {
		cte += `, list_sku_valid AS (SELECT guid, ltrim(raw_sku, '0') AS canonical FROM list_fields
		WHERE ` + digits + ` AND (length(ltrim(raw_sku, '0')) < 20 OR
		(length(ltrim(raw_sku, '0')) = 20 AND ltrim(raw_sku, '0')` + binary + ` <= '18446744073709551615'))),
	list_sku_digits(guid, remaining, bits) AS (
		SELECT guid, canonical, 0 FROM list_sku_valid UNION ALL
		SELECT guid, substr(remaining, 2), (bits * 10 + CAST(substr(remaining, 1, 1) AS INTEGER)) % 32
		FROM list_sku_digits WHERE remaining <> ''),
	list_normalized AS (SELECT list_fields.*,
		CASE WHEN (list_sku_digits.bits & 16) <> 0 THEN 'ism'
		WHEN (list_sku_digits.bits & 8) <> 0 THEN 'vpro' ELSE 'none' END AS list_sku
		FROM list_fields LEFT JOIN list_sku_digits ON list_fields.guid = list_sku_digits.guid AND remaining = '')`
	} else {
		cte += ", list_normalized AS (SELECT * FROM list_fields)"
	}

	if !versionSort {
		return cte + ", list_inventory AS (SELECT * FROM list_normalized)"
	}

	separator := "instr(remaining, '.')"
	if !repo.IsEmbedded {
		separator = "strpos(remaining, '.')"
	}

	segment := "ltrim(substr(remaining, 1, " + separator + " - 1), '0')"

	prefix := "CASE WHEN length(" + segment + ") = 0 THEN '' ELSE replace(printf('%0*d', length(" + segment + "), 0), '0', '1') END"
	if !repo.IsEmbedded {
		prefix = "repeat('1', length(" + segment + "))"
	}

	return cte + `, list_version_parts(guid, remaining, sortkey) AS (
		SELECT guid, CASE WHEN list_version = '' THEN '' ELSE list_version || '.' END, CAST('' AS TEXT)
		FROM list_normalized UNION ALL
		SELECT guid, substr(remaining, ` + separator + ` + 1), sortkey || ` + prefix + ` || '0' || ` + segment + ` || '/'
		FROM list_version_parts WHERE remaining <> ''),
	list_inventory AS (SELECT list_normalized.*, sortkey AS list_version_key FROM list_normalized
		JOIN list_version_parts ON list_normalized.guid = list_version_parts.guid AND remaining = '')`
}
