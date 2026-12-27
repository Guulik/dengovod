-- Only movements are persisted. FREE and GOAL balances are projections.
CREATE TABLE savings_pockets (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    id TEXT NOT NULL DEFAULT (lower(hex(randomblob(4)) || '-' || hex(randomblob(2)) ||
        '-4' || substr(hex(randomblob(2)), 2) ||
        '-' || substr('89ab', 1 + (random() & 3), 1) || substr(hex(randomblob(2)), 2) ||
        '-' || hex(randomblob(6)))),
    kind TEXT NOT NULL CHECK(kind IN ('FREE','GOAL')),
    name TEXT,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    archived_at DATETIME,
    PRIMARY KEY(user_id,id),
    CHECK(kind <> 'FREE' OR archived_at IS NULL),
    CHECK(kind <> 'GOAL' OR (name IS NOT NULL AND length(trim(name)) > 0))
);
CREATE UNIQUE INDEX idx_savings_one_free ON savings_pockets(user_id) WHERE kind='FREE';

CREATE TABLE savings_commands (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    command_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    canonical_request TEXT NOT NULL,
    receipt_json TEXT,
    committed_version INTEGER CHECK(committed_version IS NULL OR
        (typeof(committed_version)='integer' AND committed_version >= 0)),
    created_at DATETIME NOT NULL,
    PRIMARY KEY(user_id,command_id)
);

CREATE TABLE savings_transfers (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    command_id TEXT NOT NULL,
    line_no INTEGER NOT NULL CHECK(typeof(line_no)='integer' AND line_no >= 0),
    from_id TEXT NOT NULL,
    to_id TEXT NOT NULL,
    amount INTEGER NOT NULL CHECK(typeof(amount)='integer' AND amount BETWEEN 1 AND 9007199254740991),
    effective_at DATETIME NOT NULL,
    sequence INTEGER NOT NULL UNIQUE CHECK(typeof(sequence)='integer' AND sequence > 0),
    PRIMARY KEY(user_id,command_id,line_no),
    FOREIGN KEY(user_id,command_id) REFERENCES savings_commands(user_id,command_id),
    FOREIGN KEY(user_id,from_id) REFERENCES savings_pockets(user_id,id),
    FOREIGN KEY(user_id,to_id) REFERENCES savings_pockets(user_id,id),
    CHECK(from_id <> to_id)
);
CREATE INDEX idx_savings_transfers_user_time ON savings_transfers(user_id,effective_at,sequence);

CREATE TABLE financial_versions (
    user_id TEXT NOT NULL PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL DEFAULT 0 CHECK(typeof(revision)='integer' AND revision >= 0)
);

INSERT INTO savings_pockets(user_id,kind) SELECT id,'FREE' FROM users;
INSERT INTO financial_versions(user_id) SELECT id FROM users;

CREATE TRIGGER savings_new_profile AFTER INSERT ON users BEGIN
    INSERT INTO savings_pockets(user_id,kind,created_at) VALUES(NEW.id,'FREE',NEW.created_at);
    INSERT INTO financial_versions(user_id) VALUES(NEW.id);
END;

-- Existing writers invalidate the owner's draft in their own transaction.
-- Revision is opaque: one operation may change multiple snapshot inputs.
-- Savings commands advance it explicitly, independently of their line count.
CREATE TRIGGER revision_anchors_insert AFTER INSERT ON anchors BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_anchors_update AFTER UPDATE ON anchors BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_anchors_delete AFTER DELETE ON anchors BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;

CREATE TRIGGER revision_settings_insert AFTER INSERT ON settings BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_settings_update AFTER UPDATE ON settings BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_settings_delete AFTER DELETE ON settings BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;

CREATE TRIGGER revision_base_day_cost_history_insert AFTER INSERT ON base_day_cost_history BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_base_day_cost_history_update AFTER UPDATE ON base_day_cost_history BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_base_day_cost_history_delete AFTER DELETE ON base_day_cost_history BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;

CREATE TRIGGER revision_day_cost_overrides_insert AFTER INSERT ON day_cost_overrides BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_day_cost_overrides_update AFTER UPDATE ON day_cost_overrides BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_day_cost_overrides_delete AFTER DELETE ON day_cost_overrides BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;

CREATE TRIGGER revision_financial_events_insert AFTER INSERT ON financial_events BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_financial_events_update AFTER UPDATE ON financial_events BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_financial_events_delete AFTER DELETE ON financial_events BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;

CREATE TRIGGER revision_occurrence_states_insert AFTER INSERT ON occurrence_states BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_occurrence_states_update AFTER UPDATE ON occurrence_states BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_occurrence_states_delete AFTER DELETE ON occurrence_states BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;

CREATE TRIGGER revision_categories_insert AFTER INSERT ON categories BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_categories_update AFTER UPDATE ON categories BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_categories_delete AFTER DELETE ON categories BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;

CREATE TRIGGER revision_legacy_facts_insert AFTER INSERT ON legacy_facts BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_legacy_facts_update AFTER UPDATE ON legacy_facts BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_legacy_facts_delete AFTER DELETE ON legacy_facts BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;
