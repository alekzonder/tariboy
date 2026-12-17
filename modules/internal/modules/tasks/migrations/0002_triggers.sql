CREATE TRIGGER task_workflow_images_owner_kind_insert AFTER INSERT ON task_workflow_images
BEGIN
	UPDATE tasks SET workflow_owner_kind = CASE
		WHEN EXISTS (SELECT 1 FROM task_status_visits v WHERE v.task_id = tasks.id AND v.left_at = ''
			AND v.status_id = tasks.workflow_status AND v.owner_pool <> '') THEN 'pool'
		ELSE COALESCE((
			SELECT CASE WHEN json_extract(s.value, '$.terminal') THEN '' ELSE json_extract(s.value, '$.owner.kind') END
			FROM json_each(NEW.manifest, '$.definition.statuses') s
			WHERE json_extract(s.value, '$.id') = tasks.workflow_status
		), '') END
	WHERE workflow_digest = NEW.digest;
END;

CREATE TRIGGER task_workflow_images_owner_kind_update AFTER UPDATE OF manifest ON task_workflow_images
BEGIN
	UPDATE tasks SET workflow_owner_kind = CASE
		WHEN EXISTS (SELECT 1 FROM task_status_visits v WHERE v.task_id = tasks.id AND v.left_at = ''
			AND v.status_id = tasks.workflow_status AND v.owner_pool <> '') THEN 'pool'
		ELSE COALESCE((
			SELECT CASE WHEN json_extract(s.value, '$.terminal') THEN '' ELSE json_extract(s.value, '$.owner.kind') END
			FROM json_each(NEW.manifest, '$.definition.statuses') s
			WHERE json_extract(s.value, '$.id') = tasks.workflow_status
		), '') END
	WHERE workflow_digest = NEW.digest;
END;

CREATE TRIGGER tasks_open_blockers_status AFTER UPDATE OF status ON tasks
WHEN (OLD.status IN ('done', 'cancelled')) <> (NEW.status IN ('done', 'cancelled'))
BEGIN
	UPDATE tasks SET open_blockers = (
		SELECT COUNT(*) FROM task_relations r JOIN tasks blocker ON blocker.id = r.source_id
		WHERE r.target_id = tasks.id AND r.type = 'blocks' AND blocker.status NOT IN ('done', 'cancelled')
	) WHERE id IN (SELECT target_id FROM task_relations WHERE source_id = NEW.id AND type = 'blocks');
END;

CREATE TRIGGER tasks_started_at AFTER UPDATE OF status ON tasks
WHEN NEW.status = 'in_progress' AND OLD.status <> 'in_progress' AND NEW.started_at = ''
BEGIN
	UPDATE tasks SET started_at = NEW.updated_at WHERE id = NEW.id;
END;

CREATE TRIGGER tasks_workflow_owner_kind_insert AFTER INSERT ON tasks
WHEN NEW.workflow_digest IS NOT NULL
BEGIN
	UPDATE tasks SET workflow_owner_kind = COALESCE((
		SELECT CASE WHEN json_extract(s.value, '$.terminal') THEN '' ELSE json_extract(s.value, '$.owner.kind') END
		FROM task_workflow_images wi, json_each(wi.manifest, '$.definition.statuses') s
		WHERE wi.digest = NEW.workflow_digest AND json_extract(s.value, '$.id') = NEW.workflow_status
	), '') WHERE id = NEW.id;
END;

CREATE TRIGGER tasks_workflow_owner_kind_update AFTER UPDATE OF workflow_status, workflow_digest ON tasks
BEGIN
	UPDATE tasks SET workflow_owner_kind = CASE
		WHEN EXISTS (SELECT 1 FROM task_status_visits v WHERE v.task_id = NEW.id AND v.left_at = ''
			AND v.status_id = NEW.workflow_status AND v.owner_pool <> '') THEN 'pool'
		ELSE COALESCE((
			SELECT CASE WHEN json_extract(s.value, '$.terminal') THEN '' ELSE json_extract(s.value, '$.owner.kind') END
			FROM task_workflow_images wi, json_each(wi.manifest, '$.definition.statuses') s
			WHERE wi.digest = NEW.workflow_digest AND json_extract(s.value, '$.id') = NEW.workflow_status
		), '') END
	WHERE id = NEW.id;
END;

CREATE TRIGGER task_relations_open_blockers_delete AFTER DELETE ON task_relations
WHEN OLD.type = 'blocks'
BEGIN
	UPDATE tasks SET open_blockers = (
		SELECT COUNT(*) FROM task_relations r JOIN tasks blocker ON blocker.id = r.source_id
		WHERE r.target_id = tasks.id AND r.type = 'blocks' AND blocker.status NOT IN ('done', 'cancelled')
	) WHERE id = OLD.target_id;
END;

CREATE TRIGGER task_relations_open_blockers_insert AFTER INSERT ON task_relations
WHEN NEW.type = 'blocks'
BEGIN
	UPDATE tasks SET open_blockers = (
		SELECT COUNT(*) FROM task_relations r JOIN tasks blocker ON blocker.id = r.source_id
		WHERE r.target_id = tasks.id AND r.type = 'blocks' AND blocker.status NOT IN ('done', 'cancelled')
	) WHERE id = NEW.target_id;
END;
