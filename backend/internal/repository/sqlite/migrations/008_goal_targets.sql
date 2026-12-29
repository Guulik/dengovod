-- A target change records which deposits already existed. A later
-- target edit must never count as a new deposit or rewrite old awards.
CREATE TABLE goal_targets (
    user_id TEXT NOT NULL,
    goal_id TEXT NOT NULL,
    sequence INTEGER NOT NULL CHECK(typeof(sequence)='integer' AND sequence > 0),
    command_id TEXT NOT NULL,
    amount INTEGER CHECK(amount IS NULL OR
        (typeof(amount)='integer' AND amount BETWEEN 1 AND 9007199254740991)),
    financial_revision INTEGER NOT NULL CHECK(typeof(financial_revision)='integer' AND financial_revision >= 0),
    changed_at DATETIME NOT NULL,
    PRIMARY KEY(user_id,goal_id,sequence),
    UNIQUE(user_id,command_id),
    FOREIGN KEY(user_id,goal_id) REFERENCES savings_pockets(user_id,id) ON DELETE CASCADE
);
