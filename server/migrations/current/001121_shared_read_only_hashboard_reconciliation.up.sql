-- Hashboard allocation reconciliation moves from automatic transfer to
-- operator-confirmed review. Inventory ingestion must never assign, transfer,
-- or revoke a client/subclient allocation. Neutralize the automatic transfer
-- function so that no polling path -- current or future -- can change ownership
-- indirectly. Discrepancy detection now lives in a read-only query, and the
-- transfer itself is performed only by an explicit operator action. The
-- function body is replaced rather than dropped so any lingering call site
-- remains harmless and the signature stays stable for the down migration.
CREATE OR REPLACE FUNCTION reconcile_hosted_hashboard_replacements(target_org bigint, controller bigint, observed timestamptz)
RETURNS bigint LANGUAGE plpgsql AS $$
BEGIN
 -- Intentionally a no-op: allocations change only through an operator-confirmed
 -- replacement or revoke, never as a side effect of accepted inventory.
 RETURN 0;
END;
$$;
