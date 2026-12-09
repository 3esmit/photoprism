CREATE TABLE IF NOT EXISTS similarity_scans (
    algorithm VARCHAR(48) PRIMARY KEY,
    generation VARCHAR(40),
    manifest VARCHAR(64),
    minimum DOUBLE,
    incremental BOOLEAN
);
CREATE TABLE IF NOT EXISTS similarity_prints (
    algorithm VARCHAR(48) NOT NULL,
    file_uid VARCHAR(42) NOT NULL,
    revision VARCHAR(80),
    data LONGBLOB,
    PRIMARY KEY (algorithm, file_uid)
);
CREATE TABLE IF NOT EXISTS similarity_matches (
    generation VARCHAR(40) NOT NULL,
    left_uid VARCHAR(42) NOT NULL,
    right_uid VARCHAR(42) NOT NULL,
    left_hash VARCHAR(40),
    right_hash VARCHAR(40),
    algorithm VARCHAR(48),
    score DOUBLE,
    native DOUBLE,
    detail VARCHAR(512),
    PRIMARY KEY (generation, left_uid, right_uid)
);
CREATE TABLE IF NOT EXISTS similarity_stack_members (
    photo_uid VARCHAR(42) PRIMARY KEY,
    center_uid VARCHAR(42)
);
CREATE INDEX IF NOT EXISTS idx_similarity_matches_score ON similarity_matches (generation, score);
CREATE INDEX IF NOT EXISTS idx_similarity_stack_members_center_uid ON similarity_stack_members (center_uid);
