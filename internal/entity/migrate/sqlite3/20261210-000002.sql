CREATE TABLE IF NOT EXISTS similarity_review_decisions (
  owner VARCHAR(42) NOT NULL,
  left_uid VARCHAR(80) NOT NULL,
  right_uid VARCHAR(80) NOT NULL,
  album_uid VARCHAR(42) NOT NULL DEFAULT '',
  PRIMARY KEY (owner, left_uid, right_uid)
);
