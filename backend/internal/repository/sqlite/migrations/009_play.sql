-- No rows until this owner explicitly changes play settings.
CREATE TABLE play_settings (
    user_id TEXT PRIMARY KEY NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    version TEXT NOT NULL DEFAULT '0',
    enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0,1)),
    boss_goal_id TEXT,
    FOREIGN KEY(user_id,boss_goal_id) REFERENCES savings_pockets(user_id,id)
);

CREATE TABLE play_commands (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    command_id TEXT NOT NULL,
    request TEXT NOT NULL,
    version TEXT NOT NULL,
    PRIMARY KEY(user_id,command_id)
);

CREATE TABLE play_challenges (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    start_id TEXT NOT NULL,
    goal_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK(kind IN ('save','runway')),
    started_at DATETIME NOT NULL,
    stopped_at DATETIME,
    deadline TEXT,
    target INTEGER,
    initial_days INTEGER,
    extra_days INTEGER,
    PRIMARY KEY(user_id,start_id),
    FOREIGN KEY(user_id,goal_id) REFERENCES savings_pockets(user_id,id),
    CHECK(
        (kind='save' AND deadline IS NOT NULL AND typeof(target)='integer'
            AND target BETWEEN 1 AND 9007199254740991 AND initial_days IS NULL AND extra_days IS NULL)
        OR
        (kind='runway' AND deadline IS NULL AND target IS NULL
            AND typeof(initial_days)='integer' AND initial_days BETWEEN 0 AND 365
            AND typeof(extra_days)='integer' AND extra_days BETWEEN 1 AND 366-initial_days)
    )
);
CREATE UNIQUE INDEX play_active_kind ON play_challenges(user_id,kind) WHERE stopped_at IS NULL;
