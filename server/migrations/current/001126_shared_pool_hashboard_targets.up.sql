-- Hashboard pool intent follows the durable board, like hosted allocations.
-- Module identity, module slot and installation changes on the same controller
-- keep the assignment. Installation on another controller retires it.
-- Each board keeps one assignment row. History of earlier installations of the
-- same board merges into that row; operation targets keep their own versions.

CREATE TEMP TABLE pool_hashboard_target ON COMMIT DROP AS
SELECT i.id AS installation_id, i.hashboard_id FROM hashboard_installation i;
CREATE UNIQUE INDEX ON pool_hashboard_target(installation_id);

-- The survivor is the active assignment, else the most recent generation.
CREATE TEMP TABLE pool_hashboard_assignment ON COMMIT DROP AS
SELECT DISTINCT ON (a.organization_id, m.hashboard_id)
 a.organization_id, a.target_id AS installation_id, m.hashboard_id
FROM pool_configuration_assignment a
JOIN pool_hashboard_target m ON m.installation_id = a.target_id
WHERE a.target_kind = 'hashboard_installation'
ORDER BY a.organization_id, m.hashboard_id, (a.retired_at IS NULL) DESC, a.updated_at DESC, a.target_id DESC;

ALTER TABLE pool_configuration_operation_target DROP CONSTRAINT fk_pool_configuration_operation_target_assignment;
ALTER TABLE pool_configuration_observation DROP CONSTRAINT fk_pool_configuration_observation_assignment;
ALTER TABLE pool_configuration_assignment DROP CONSTRAINT pool_configuration_assignment_target_kind_check;
ALTER TABLE pool_configuration_assignment DISABLE TRIGGER USER;
ALTER TABLE pool_configuration_operation_target DISABLE TRIGGER USER;
ALTER TABLE pool_lifecycle_transition DISABLE TRIGGER USER;

-- Readback evidence belongs to one assignment generation. Keep only the survivor's.
DELETE FROM pool_configuration_observation o
WHERE o.target_kind = 'hashboard_installation' AND NOT EXISTS (
 SELECT 1 FROM pool_hashboard_assignment s
 WHERE s.organization_id = o.organization_id AND s.installation_id = o.target_id
);
UPDATE pool_configuration_observation o SET target_kind = 'hashboard', target_id = m.hashboard_id
FROM pool_hashboard_target m WHERE o.target_kind = 'hashboard_installation' AND m.installation_id = o.target_id;

DELETE FROM pool_configuration_assignment a
WHERE a.target_kind = 'hashboard_installation' AND NOT EXISTS (
 SELECT 1 FROM pool_hashboard_assignment s
 WHERE s.organization_id = a.organization_id AND s.installation_id = a.target_id
);
UPDATE pool_configuration_assignment a SET target_kind = 'hashboard', target_id = s.hashboard_id
FROM pool_hashboard_assignment s
WHERE a.target_kind = 'hashboard_installation' AND s.organization_id = a.organization_id AND s.installation_id = a.target_id;

-- One reviewed operation cannot target two installations of one board. Keep the
-- newest row if older data contains that case.
DELETE FROM pool_configuration_operation_target t
USING pool_hashboard_target m, pool_configuration_operation_target newer, pool_hashboard_target newer_board
WHERE t.target_kind = 'hashboard_installation' AND m.installation_id = t.target_id
 AND newer.operation_id = t.operation_id AND newer.target_kind = 'hashboard_installation'
 AND newer_board.installation_id = newer.target_id AND newer_board.hashboard_id = m.hashboard_id
 AND (newer.updated_at, newer.target_id) > (t.updated_at, t.target_id);
UPDATE pool_configuration_operation_target t SET target_kind = 'hashboard', target_id = m.hashboard_id
FROM pool_hashboard_target m WHERE t.target_kind = 'hashboard_installation' AND m.installation_id = t.target_id;

UPDATE pool_lifecycle_transition l SET target_kind = 'hashboard', target_id = m.hashboard_id
FROM pool_hashboard_target m WHERE l.target_kind = 'hashboard_installation' AND m.installation_id = l.target_id;

-- Reviewed board bindings no longer carry installation, module or slot. Work
-- compares the stored text with a freshly encoded binding, so remove those
-- fields from the stored text exactly as the current encoder omits them.
UPDATE pool_configuration_operation_target SET reviewed_binding = regexp_replace(reviewed_binding,
 '"Board":\{"InstallationID":-?\d+,"HashboardID":(-?\d+),"ModuleID":-?\d+,"Position":-?\d+,', '"Board":{"HashboardID":\1,')
WHERE target_kind = 'hashboard' AND reviewed_binding LIKE '%"InstallationID":%';
UPDATE pool_lifecycle_transition SET reviewed_binding = regexp_replace(reviewed_binding,
 '"Board":\{"InstallationID":-?\d+,"HashboardID":(-?\d+),"ModuleID":-?\d+,"Position":-?\d+,', '"Board":{"HashboardID":\1,')
WHERE target_kind = 'hashboard' AND reviewed_binding LIKE '%"InstallationID":%';
-- Accepted removals read their target and binding from the review itself.
-- Reviews are immutable to the application; this upgrade changes only identity.
ALTER TABLE pool_configuration_review DISABLE TRIGGER pool_configuration_review_immutable;
UPDATE pool_configuration_review r SET targets = (
 SELECT jsonb_agg(CASE WHEN m.hashboard_id IS NULL THEN e ELSE
  jsonb_set(jsonb_set(jsonb_set(e, '{Change,Target,Kind}', '"hashboard"'), '{Change,Target,ID}', to_jsonb(m.hashboard_id)),
   '{Binding}', to_jsonb(regexp_replace(e->>'Binding',
    '"Board":\{"InstallationID":-?\d+,"HashboardID":(-?\d+),"ModuleID":-?\d+,"Position":-?\d+,', '"Board":{"HashboardID":\1,')))
  END ORDER BY x.ord)
 FROM jsonb_array_elements(r.targets) WITH ORDINALITY x(e, ord)
 LEFT JOIN pool_hashboard_target m ON e->'Change'->'Target'->>'Kind' = 'hashboard_installation'
  AND m.installation_id = (e->'Change'->'Target'->>'ID')::bigint AND jsonb_typeof(e->'Binding') = 'string')
WHERE r.targets @> '[{"Change":{"Target":{"Kind":"hashboard_installation"}}}]';
ALTER TABLE pool_configuration_review ENABLE TRIGGER pool_configuration_review_immutable;

ALTER TABLE pool_configuration_assignment ENABLE TRIGGER USER;
ALTER TABLE pool_configuration_operation_target ENABLE TRIGGER USER;
ALTER TABLE pool_lifecycle_transition ENABLE TRIGGER USER;
ALTER TABLE pool_configuration_assignment ADD CONSTRAINT pool_configuration_assignment_target_kind_check
 CHECK (target_kind IN ('device','hashboard'));
ALTER TABLE pool_configuration_operation_target ADD CONSTRAINT fk_pool_configuration_operation_target_assignment
 FOREIGN KEY (organization_id, target_kind, target_id)
 REFERENCES pool_configuration_assignment(organization_id, target_kind, target_id);
ALTER TABLE pool_configuration_observation ADD CONSTRAINT fk_pool_configuration_observation_assignment
 FOREIGN KEY (organization_id, target_kind, target_id)
 REFERENCES pool_configuration_assignment(organization_id, target_kind, target_id) ON DELETE CASCADE;

DROP INDEX idx_pool_configuration_operation_target_group_attempt;
CREATE INDEX idx_pool_configuration_operation_target_group_attempt
 ON pool_configuration_operation_target(physical_attempt_id) WHERE target_kind = 'hashboard';

-- Effective board intent follows the board as well. Prefer the row of the
-- board's current installation; the board's other rows describe old placements.
DELETE FROM pool_configuration_board_intent p
USING pool_configuration_board_intent preferred
LEFT JOIN hashboard_installation preferred_installation ON preferred_installation.id = preferred.installation_id
WHERE preferred.organization_id = p.organization_id AND preferred.hashboard_id = p.hashboard_id
 AND preferred.installation_id <> p.installation_id
 AND (preferred_installation.removed_at IS NULL, preferred.updated_at, preferred.installation_id)
  > ((SELECT i.removed_at IS NULL FROM hashboard_installation i WHERE i.id = p.installation_id), p.updated_at, p.installation_id);
ALTER TABLE pool_configuration_board_intent DROP CONSTRAINT pool_configuration_board_intent_pkey;
ALTER TABLE pool_configuration_board_intent DROP COLUMN installation_id;
ALTER TABLE pool_configuration_board_intent ADD PRIMARY KEY (organization_id, hashboard_id);

-- Assignment and edit validation require the board to be installed on the
-- controller, in any module or slot.
CREATE OR REPLACE FUNCTION validate_pool_assignment_installation() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.target_kind = 'hashboard' AND NEW.retired_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM hashboard_installation i
        JOIN hashboard h ON h.id = i.hashboard_id
        WHERE i.hashboard_id = NEW.target_id AND h.org_id = NEW.organization_id
          AND i.device_id = NEW.device_id AND i.removed_at IS NULL
    ) THEN
        RAISE EXCEPTION 'pool assignment requires the hashboard to be installed on its controller' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION validate_pool_assignment_adoption() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    configuration_owner BIGINT;
    equipment_owner BIGINT;
BEGIN
    IF NEW.operation_id IS NOT NULL THEN RETURN NEW; END IF;
    SELECT COALESCE(account_id,0) INTO configuration_owner FROM pool_configuration
        WHERE organization_id=NEW.organization_id AND configuration_id=NEW.configuration_id;
    IF NEW.target_kind='hashboard' THEN
        SELECT COALESCE(a.subclient_id,a.client_id,0) INTO equipment_owner
        FROM hashboard_installation i
        LEFT JOIN hosted_account_asset a ON a.organization_id=NEW.organization_id AND a.kind=7 AND a.asset_id=i.hashboard_id
        WHERE i.hashboard_id=NEW.target_id AND i.device_id=NEW.device_id AND i.removed_at IS NULL;
    ELSE
        SELECT COALESCE(a.subclient_id,a.client_id,0) INTO equipment_owner
        FROM device d JOIN discovered_device dd ON dd.id=d.discovered_device_id AND dd.org_id=d.org_id
        LEFT JOIN hosted_account_asset a ON a.organization_id=d.org_id AND a.kind=5 AND a.asset_id=d.id
        WHERE d.id=NEW.target_id AND d.org_id=NEW.organization_id AND dd.device_class=1 AND d.deleted_at IS NULL;
        IF equipment_owner IS NULL THEN
            -- Whole-container ownership is derived from every current board,
            -- using the same complete membership as the import collector.
            -- Missing membership must not count as operator-owned hardware.
            SELECT min(COALESCE(a.subclient_id,a.client_id,0)) INTO equipment_owner
            FROM device d JOIN discovered_device dd ON dd.id=d.discovered_device_id AND dd.org_id=d.org_id
            JOIN container_tank t ON t.device_id=d.id AND t.present
            JOIN container_module m ON m.tank_id=t.id AND m.retired_at IS NULL
            LEFT JOIN hosted_module_membership membership ON membership.module_id=m.id AND membership.org_id=d.org_id
            LEFT JOIN LATERAL unnest(membership.board_ids) b(id) ON true
            LEFT JOIN hosted_account_asset a ON a.organization_id=d.org_id AND a.kind=7 AND a.asset_id=b.id
            WHERE d.id=NEW.target_id AND d.org_id=NEW.organization_id AND dd.device_class=2
              AND d.deleted_at IS NULL AND dd.deleted_at IS NULL
            HAVING count(*)>0 AND bool_and(membership.module_id IS NOT NULL)
              AND count(DISTINCT COALESCE(a.subclient_id,a.client_id,0))=1;
        END IF;
    END IF;
    IF equipment_owner IS NULL OR configuration_owner IS DISTINCT FROM equipment_owner THEN
        RAISE EXCEPTION 'pool adoption requires the current equipment owner' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION retire_reallocated_pool_assignments(organization bigint, controller bigint, asset_kind integer, asset bigint)
RETURNS void LANGUAGE SQL AS $$
 WITH retired AS (
  UPDATE pool_configuration_assignment a SET retired_at=CURRENT_TIMESTAMP,
   version=a.version+1,updated_at=CURRENT_TIMESTAMP
  WHERE a.organization_id=organization AND a.retired_at IS NULL
   -- A placement move must not discard retained activation intent. The board
   -- observation still advances; normal identity checks stop automatic handoff.
   AND NOT (a.target_kind='device' AND EXISTS (
    SELECT 1 FROM mining_group_pool_handoff h
    WHERE h.organization_id=a.organization_id AND h.device_id=a.device_id AND h.placement_pending))
   AND ((a.target_kind='device' AND a.device_id=controller) OR
    (a.target_kind='hashboard' AND asset_kind=7 AND a.target_id=asset))
  RETURNING a.organization_id,a.target_kind,a.target_id
 )
 UPDATE pool_configuration_operation_target t SET state='superseded',updated_at=CURRENT_TIMESTAMP
 FROM retired a WHERE t.organization_id=a.organization_id AND t.target_kind=a.target_kind AND t.target_id=a.target_id
  AND t.state IN ('pending','applying','failed','different','applied_unverified');
$$;

CREATE OR REPLACE FUNCTION protect_activation_pool_handoff() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE org bigint; controller bigint; kind text; target bigint;
BEGIN
 org := CASE WHEN TG_OP='INSERT' THEN NEW.organization_id ELSE OLD.organization_id END;
 controller := CASE WHEN TG_OP='INSERT' THEN NEW.device_id ELSE OLD.device_id END;
 kind := CASE WHEN TG_OP='INSERT' THEN NEW.target_kind ELSE OLD.target_kind END;
 target := CASE WHEN TG_OP='INSERT' THEN NEW.target_id ELSE OLD.target_id END;
 IF EXISTS (SELECT 1 FROM mining_group_pool_handoff h WHERE h.organization_id=org AND h.device_id=controller
   AND h.placement_pending AND (kind='device' OR NOT COALESCE((h.captured->>'PartialTransfer')::boolean,false)))
 OR EXISTS (SELECT 1 FROM activation_pool_board_intent p
   WHERE p.organization_id=org AND kind='hashboard' AND p.hashboard_id=target) THEN
  RAISE EXCEPTION 'Pool assignment is waiting for hashboard placement recovery.';
 END IF;
 RETURN CASE WHEN TG_OP='DELETE' THEN OLD ELSE NEW END;
END;
$$;

CREATE OR REPLACE FUNCTION advance_pool_configuration_assignments() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    -- A board target is the durable board. Its retired generation can take the
    -- board's new controller when the board is assigned again there.
    IF TG_OP = 'UPDATE' AND ((NEW.organization_id, NEW.target_kind, NEW.target_id)
       IS DISTINCT FROM (OLD.organization_id, OLD.target_kind, OLD.target_id)
       OR (NEW.device_id <> OLD.device_id AND (OLD.retired_at IS NULL OR NEW.target_kind <> 'hashboard'))) THEN
        RAISE EXCEPTION 'pool assignment identity is immutable' USING ERRCODE = '23514';
    END IF;
    -- Retain tombstones so an old review cannot mistake a retired/reassigned
    -- target for equipment that has never had an assignment.
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'retire pool assignments instead of deleting them' USING ERRCODE = '23514';
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.version <> OLD.version + 1 THEN
        RAISE EXCEPTION 'pool assignment version must advance' USING ERRCODE = '23514';
    END IF;
    IF NEW.retired_at IS NULL AND EXISTS (
        SELECT 1 FROM pool_configuration_assignment a
        WHERE a.organization_id = NEW.organization_id AND a.device_id = NEW.device_id
          AND a.target_kind <> NEW.target_kind AND a.retired_at IS NULL
    ) THEN
        RAISE EXCEPTION 'retire whole-device intent before assigning hashboards or vice versa' USING ERRCODE = '23514';
    END IF;
    UPDATE pool_configuration SET assignment_version = assignment_version + 1
    WHERE organization_id = NEW.organization_id AND configuration_id = NEW.configuration_id;
    IF TG_OP = 'UPDATE' AND OLD.configuration_id <> NEW.configuration_id THEN
        UPDATE pool_configuration SET assignment_version = assignment_version + 1
        WHERE organization_id = OLD.organization_id AND configuration_id = OLD.configuration_id;
    END IF;
    RETURN NEW;
END;
$$;

-- Reviews of the previous target keys must be prepared again.
UPDATE pool_configuration SET assignment_version = assignment_version + 1;
