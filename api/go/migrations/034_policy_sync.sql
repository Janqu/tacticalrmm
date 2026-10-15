CREATE TABLE IF NOT EXISTS go_policy_sync (
    id smallint PRIMARY KEY CHECK (id = 1),
    generation bigint NOT NULL CHECK (generation > 0),
    completed_generation bigint NOT NULL DEFAULT 0,
    CHECK (completed_generation >= 0 AND completed_generation <= generation)
);
