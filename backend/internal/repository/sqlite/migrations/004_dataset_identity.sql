CREATE TABLE dataset_identity (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    dataset_id TEXT NOT NULL CHECK (length(dataset_id) = 36)
);

-- UUIDv4. This row is inserted only by the migration, never on reopen.
INSERT INTO dataset_identity (singleton, dataset_id)
VALUES (1, lower(hex(randomblob(4)) || '-' || hex(randomblob(2)) ||
    '-4' || substr(hex(randomblob(2)), 2) ||
    '-' || substr('89ab', 1 + (random() & 3), 1) || substr(hex(randomblob(2)), 2) ||
    '-' || hex(randomblob(6))));
