-- Migration 021: take MN back out of modem_flags
--
-- MN is an operating-condition flag: FTS-5001.006 section 5.1 lists it beside
-- CM, MO and LO as "Compressed mail packets will not be processed
-- automatically". It says nothing about the modem; MNP is a different flag.
--
-- The flag table had it right until 936af9f (2026-02-03) changed the entry to
-- category "modem" with the description "No MNP error correction". The parser
-- copies every flag of that category into modem_flags, so from the next import
-- on MN was stored there as well as in flags, shown among a node's modem flags
-- and counted in the PSTN analytics modem-flag totals.
--
-- nodes:  7,536 rows, 24 nodes, 2026-02-04 to 2026-12-14 (zone 1: 1 node,
--         zone 2: 23). The other 654,622 rows that carry MN, back to 1989,
--         were imported before the change and have it in flags only.
-- points: 107,087 rows, 377 points, 1994-07-15 to 2025-05-30. The pointlist
--         archive was imported after the change, so every point row with MN
--         has it in modem_flags.
--
-- New imports are correct once the fixed parser binary is deployed; run this
-- after that deploy, or the next nightly import puts MN back for that day.
-- Cleaning the stored rows also keeps the 24 nodes from showing a spurious
-- "modem_flags changed" entry in their history on the first nodelist imported
-- after the deploy.
--
-- The rewrite removes the element 'MN' from the array and touches nothing
-- else; 4,710 node rows and 6,772 point rows end up with an empty array.
--
-- Verified read-only before running:
--   * every affected row in both tables still has MN in flags, so the change
--     can be undone from flags if it ever needs to be
--   * no point row has MN in flags without also having it in modem_flags
--
-- Re-runnable: a second run matches nothing. modem_flags is not part of either
-- table's sorting or partition key. Both tables are partitioned by zone; watch
-- the mutations with:
--   SELECT * FROM system.mutations WHERE table IN ('nodes', 'points') AND NOT is_done;

ALTER TABLE nodelistdb.nodes
UPDATE modem_flags = arrayFilter(x -> x != 'MN', modem_flags)
WHERE has(modem_flags, 'MN');

ALTER TABLE nodelistdb.points
UPDATE modem_flags = arrayFilter(x -> x != 'MN', modem_flags)
WHERE has(modem_flags, 'MN');

-- Expected afterwards: 0 and 0, and still 0 after the next import.
--   SELECT count() FROM nodelistdb.nodes  WHERE has(modem_flags, 'MN');
--   SELECT count() FROM nodelistdb.points WHERE has(modem_flags, 'MN');
--
-- MN must still be where it belongs: 662,158 and 107,087.
--   SELECT count() FROM nodelistdb.nodes  WHERE has(flags, 'MN');
--   SELECT count() FROM nodelistdb.points WHERE has(flags, 'MN');
