CREATE TABLE IF NOT EXISTS similarity_scans (
    algorithm TEXT PRIMARY KEY,
    generation TEXT,
    manifest TEXT,
    minimum REAL,
    incremental BOOLEAN
);
CREATE TABLE IF NOT EXISTS similarity_prints (
    algorithm TEXT NOT NULL,
    file_uid TEXT NOT NULL,
    revision TEXT,
    data BLOB,
    PRIMARY KEY (algorithm, file_uid)
);
CREATE TABLE IF NOT EXISTS similarity_matches (
    generation TEXT NOT NULL,
    left_uid TEXT NOT NULL,
    right_uid TEXT NOT NULL,
    left_hash TEXT,
    right_hash TEXT,
    algorithm TEXT,
    score REAL,
    native REAL,
    detail TEXT,
    PRIMARY KEY (generation, left_uid, right_uid)
);
CREATE TABLE IF NOT EXISTS similarity_stack_members (
    photo_uid TEXT PRIMARY KEY,
    center_uid TEXT
);
CREATE INDEX IF NOT EXISTS idx_similarity_matches_score ON similarity_matches (generation, score);
CREATE INDEX IF NOT EXISTS idx_similarity_stack_members_center_uid ON similarity_stack_members (center_uid);
