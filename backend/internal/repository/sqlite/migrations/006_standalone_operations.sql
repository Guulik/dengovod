-- Original recurrence rules and posted snapshots stay in place. Only edits
-- and deletions create exceptions. A NULL replacement is a permanent deletion.
CREATE UNIQUE INDEX financial_events_owner_id ON financial_events(user_id,id);
CREATE TABLE operation_exceptions (
    user_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    original_date TEXT NOT NULL,
    replacement_id TEXT,
    PRIMARY KEY(user_id,event_id,original_date),
    UNIQUE(user_id,replacement_id),
    FOREIGN KEY(user_id,event_id) REFERENCES financial_events(user_id,id),
    FOREIGN KEY(user_id,replacement_id) REFERENCES financial_events(user_id,id),
    CHECK(event_id <> replacement_id)
);

CREATE TRIGGER operation_single_replacement BEFORE INSERT ON operation_exceptions
WHEN EXISTS (SELECT 1 FROM operation_exceptions WHERE user_id=NEW.user_id AND replacement_id=NEW.event_id)
  OR EXISTS (SELECT 1 FROM operation_exceptions WHERE user_id=NEW.user_id AND event_id=NEW.replacement_id)
  OR EXISTS (SELECT 1 FROM financial_events WHERE id=NEW.replacement_id AND (recurrence_type<>'NONE' OR deleted_at IS NOT NULL))
BEGIN
    SELECT RAISE(ABORT,'invalid operation replacement');
END;

-- Further edits update the same NONE event. Only deletion changes the link.
CREATE TRIGGER operation_fixed_key BEFORE UPDATE ON operation_exceptions
WHEN OLD.user_id<>NEW.user_id OR OLD.event_id<>NEW.event_id OR OLD.original_date<>NEW.original_date
  OR NEW.replacement_id IS NOT NULL OR OLD.replacement_id IS NULL
BEGIN
    SELECT RAISE(ABORT,'immutable operation key');
END;

CREATE TRIGGER revision_operation_insert AFTER INSERT ON operation_exceptions BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_operation_update AFTER UPDATE ON operation_exceptions BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_operation_delete AFTER DELETE ON operation_exceptions BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;

CREATE TABLE operation_commands (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    command_id TEXT NOT NULL,
    canonical_request TEXT NOT NULL,
    receipt_json TEXT NOT NULL,
    created_at DATETIME NOT NULL,
    PRIMARY KEY(user_id,command_id)
);
