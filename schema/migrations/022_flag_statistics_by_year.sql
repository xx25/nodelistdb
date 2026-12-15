-- Migration 022: one row per flag, year and network in flag_statistics
--
-- A row of flag_statistics is meant to say how many different nodes carried
-- a flag in a year. The rows of 1986 to 2024 do: one per flag and year,
-- dated December 31. The statement the importer ran after each nodelist did
-- something else. It counted the nodes of that one nodelist and dated the
-- row by it, and since the date is part of the table's key, every import
-- added a row per flag instead of replacing the year's. With a nodelist a
-- day that left 78 rows per flag for 2025 and one more every night of 2026,
-- each with another number, and /analytics/flag listed those years once for
-- every row.
--
-- The importer now recomputes the whole year of the nodelist it imported and
-- dates the rows December 31, so they replace the ones written the night
-- before (internal/storage/analytics_operations.go, flagStatisticsYearSQL).
-- This migration brings the stored rows to that form: it computes every
-- year of every network again from nodes, with the same definitions, into a
-- new table, and swaps it in.
--
-- Two more things change with it, both in the importer's statement as well:
--   * the flags filed in the Internet configuration are taken from its keys.
--     They were picked out of its text as any three capitals between quotes,
--     which missed IP and INO4;
--   * of several nodes that carry a flag in the nodelist where it first
--     appears, the first is the one with the lowest address. It was whichever
--     the engine came to first, and could differ from run to run.
--
-- Run it after the importer that writes yearly rows is deployed, with the
-- nightly sync held (flock /opt/nodelistdb/sync.lock): an import between the
-- INSERT and the EXCHANGE would write to the table that is about to be
-- swapped out. The database must be Atomic, as it is by default.
--
-- The old rows stay in flag_statistics_new after the swap, and a second
-- EXCHANGE puts them back. Drop that table when satisfied. It is also what
-- stops a second run of this file: the CREATE fails while it exists, so the
-- copy to go back to is never emptied by accident. If the INSERT fails,
-- drop the new table and start over.
--
-- Run the INSERT into an emptied copy again after nodes are deleted and
-- imported anew: the importer replaces a year's rows but cannot take back
-- the row of a flag that no nodelist of the year has any more.
--
-- On 32 million rows the INSERT takes ten seconds on a fast machine and a
-- few hundred megabytes.

CREATE TABLE nodelistdb.flag_statistics_new AS nodelistdb.flag_statistics;

INSERT INTO nodelistdb.flag_statistics_new
    (flag, year, nodelist_date, domain, unique_nodes, total_nodes_in_year,
     first_zone, first_net, first_node, first_nodelist_date, first_day_number,
     first_system_name, first_location, first_sysop_name, first_phone,
     first_node_type, first_region, first_max_speed, first_is_cm, first_is_mo,
     first_has_inet, first_raw_line)
WITH
-- Every flag of every stored node
node_flags AS (
    SELECT
        toString(domain) AS domain, zone, net, node, conflict_sequence, nodelist_date,
        arrayJoin(arrayConcat(
            flags,
            modem_flags,
            arrayMap(p -> splitByChar('.', p)[2], arrayFilter(
                p -> startsWith(p, 'protocols.') OR startsWith(p, 'defaults.') OR startsWith(p, 'email_protocols.'),
                JSONAllPaths(internet_config))),
            arrayMap(x -> assumeNotNull(x), internet_config.info_flags.:`Array(Nullable(String))`)
        )) AS flag
    FROM nodelistdb.nodes
),
-- How many different nodes carried each flag in each year
flag_year_stats AS (
    SELECT domain, flag, toYear(nodelist_date) AS year, uniqExact((zone, net, node)) AS unique_nodes
    FROM node_flags
    GROUP BY domain, flag, year
),
-- Where each flag first appears: the earliest nodelist, and in it the
-- lowest address
first_keys AS (
    SELECT domain, flag, min((nodelist_date, zone, net, node, conflict_sequence)) AS k
    FROM node_flags
    GROUP BY domain, flag
),
-- That node's row
first_rows AS (
    SELECT
        fk.domain AS domain, fk.flag AS flag,
        n.zone AS zone, n.net AS net, n.node AS node, n.nodelist_date AS nodelist_date,
        n.day_number AS day_number, n.system_name AS system_name, n.location AS location,
        n.sysop_name AS sysop_name, n.phone AS phone, toString(n.node_type) AS node_type,
        n.region AS region, n.max_speed AS max_speed, n.is_cm AS is_cm, n.is_mo AS is_mo,
        n.has_inet AS has_inet, n.raw_line AS raw_line
    FROM nodelistdb.nodes AS n
    INNER JOIN first_keys AS fk
        ON toString(n.domain) = fk.domain
       AND n.nodelist_date = tupleElement(fk.k, 1)
       AND n.zone = tupleElement(fk.k, 2)
       AND n.net = tupleElement(fk.k, 3)
       AND n.node = tupleElement(fk.k, 4)
       AND n.conflict_sequence = tupleElement(fk.k, 5)
    WHERE n.nodelist_date IN (SELECT tupleElement(k, 1) FROM first_keys)
    LIMIT 1 BY fk.domain, fk.flag
),
-- How many different nodes each year had
year_nodes AS (
    SELECT toString(domain) AS domain, toYear(nodelist_date) AS year, uniqExact((zone, net, node)) AS total_nodes
    FROM nodelistdb.nodes
    GROUP BY domain, year
)
SELECT
    s.flag,
    toUInt16(s.year),
    toDate(concat(toString(s.year), '-12-31')),
    s.domain,
    s.unique_nodes,
    t.total_nodes,
    f.zone, f.net, f.node, f.nodelist_date, f.day_number,
    f.system_name, f.location, f.sysop_name, f.phone,
    f.node_type, f.region, f.max_speed, f.is_cm, f.is_mo,
    f.has_inet, f.raw_line
FROM flag_year_stats AS s
INNER JOIN first_rows AS f ON s.domain = f.domain AND s.flag = f.flag
INNER JOIN year_nodes AS t ON s.domain = t.domain AND s.year = t.year;

-- Check before swapping: one row per flag, year and network, and every
-- flag and year that had a row before still has one unless the flag itself
-- is gone from nodes.
--   SELECT count(), uniqExact(flag, year, domain) FROM nodelistdb.flag_statistics_new;
--   SELECT count() FROM (SELECT DISTINCT flag, year, domain FROM nodelistdb.flag_statistics) AS o
--     LEFT ANTI JOIN nodelistdb.flag_statistics_new AS n USING (flag, year, domain);

EXCHANGE TABLES nodelistdb.flag_statistics AND nodelistdb.flag_statistics_new;

-- After verifying the swap:
-- DROP TABLE nodelistdb.flag_statistics_new;
