CREATE TABLE IF NOT EXISTS similarity_distinct_pairs (
  left_uid VARCHAR(42) NOT NULL,
  right_uid VARCHAR(42) NOT NULL,
  reviewed_by VARCHAR(42) NOT NULL,
  PRIMARY KEY (left_uid, right_uid)
);
