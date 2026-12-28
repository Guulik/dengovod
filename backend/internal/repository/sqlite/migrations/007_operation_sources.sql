-- No row means FREE. Both sources follow the original operation key even
-- when the effective plan is a replacement with a different date or kind.
CREATE TABLE savings_plan_sources (
    user_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    original_date TEXT NOT NULL,
    goal_id TEXT NOT NULL,
    PRIMARY KEY(user_id,event_id,original_date),
    FOREIGN KEY(user_id,event_id) REFERENCES financial_events(user_id,id),
    FOREIGN KEY(user_id,goal_id) REFERENCES savings_pockets(user_id,id)
);
CREATE INDEX idx_savings_plan_goal ON savings_plan_sources(user_id,goal_id);

CREATE UNIQUE INDEX occurrence_states_owner_key ON occurrence_states(user_id,event_id,occurrence_date);
CREATE TABLE savings_funding (
    user_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    original_date TEXT NOT NULL,
    goal_id TEXT NOT NULL,
    PRIMARY KEY(user_id,event_id,original_date),
    FOREIGN KEY(user_id,event_id) REFERENCES financial_events(user_id,id),
    FOREIGN KEY(user_id,goal_id) REFERENCES savings_pockets(user_id,id),
    FOREIGN KEY(user_id,event_id,original_date) REFERENCES occurrence_states(user_id,event_id,occurrence_date)
);
CREATE INDEX idx_savings_funding_goal ON savings_funding(user_id,goal_id);

CREATE TRIGGER plan_source_goal BEFORE INSERT ON savings_plan_sources
WHEN NOT EXISTS (SELECT 1 FROM savings_pockets
 WHERE user_id=NEW.user_id AND id=NEW.goal_id AND kind='GOAL' AND archived_at IS NULL)
BEGIN
    SELECT RAISE(ABORT,'invalid plan source');
END;
CREATE TRIGGER funding_confirmed_expense BEFORE INSERT ON savings_funding
WHEN NOT EXISTS (SELECT 1 FROM savings_pockets
 WHERE user_id=NEW.user_id AND id=NEW.goal_id AND kind='GOAL' AND archived_at IS NULL)
 OR NOT EXISTS (SELECT 1 FROM occurrence_states
 WHERE user_id=NEW.user_id AND event_id=NEW.event_id AND occurrence_date=NEW.original_date
 AND status='CONFIRMED' AND kind='EXPENSE' AND counts_toward_day_budget=0)
BEGIN
    SELECT RAISE(ABORT,'invalid expense funding');
END;
CREATE TRIGGER funded_expense_immutable BEFORE UPDATE ON occurrence_states
WHEN EXISTS (SELECT 1 FROM savings_funding
 WHERE user_id=OLD.user_id AND event_id=OLD.event_id AND original_date=OLD.occurrence_date)
BEGIN
    SELECT RAISE(ABORT,'unconfirm funded expense before changing it');
END;

-- Reassignments remove the previous link and insert the new one.
CREATE TRIGGER fixed_plan_source BEFORE UPDATE ON savings_plan_sources BEGIN
    SELECT RAISE(ABORT,'immutable plan source');
END;
CREATE TRIGGER fixed_funding BEFORE UPDATE ON savings_funding BEGIN
    SELECT RAISE(ABORT,'immutable funding');
END;
CREATE TRIGGER revision_plan_source_insert AFTER INSERT ON savings_plan_sources BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_plan_source_delete AFTER DELETE ON savings_plan_sources BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;
CREATE TRIGGER revision_funding_insert AFTER INSERT ON savings_funding BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER revision_funding_delete AFTER DELETE ON savings_funding BEGIN
    UPDATE financial_versions SET revision=revision+1 WHERE user_id=OLD.user_id;
END;
