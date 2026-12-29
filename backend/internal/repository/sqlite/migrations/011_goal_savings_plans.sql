-- Each revision is also the receipt. Clearing both fields keeps its sequence.
CREATE TABLE goal_savings_plans (
    user_id TEXT NOT NULL,
    goal_id TEXT NOT NULL,
    sequence INTEGER NOT NULL CHECK(typeof(sequence)='integer' AND sequence > 0),
    command_id TEXT NOT NULL,
    monthly_kopecks INTEGER CHECK(monthly_kopecks IS NULL OR
        (typeof(monthly_kopecks)='integer' AND monthly_kopecks BETWEEN 1 AND 9007199254740991)),
    deadline TEXT CHECK(deadline IS NULL OR
        (deadline >= '0001-01-01' AND date(deadline,'+0 days') IS deadline)),
    changed_at DATETIME NOT NULL,
    PRIMARY KEY(user_id,goal_id,sequence),
    UNIQUE(user_id,command_id),
    FOREIGN KEY(user_id,goal_id) REFERENCES savings_pockets(user_id,id) ON DELETE CASCADE
);
