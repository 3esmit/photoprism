-- Optional MariaDB change tokens for full-library similarity reads.
-- Run with the application stopped, then set PHOTOPRISM_SIMILARITY_READ_CACHE=true.
-- A published match generation is immutable. Change similarity_scans when publishing it.
CREATE TABLE IF NOT EXISTS similarity_read_revisions (
  scope varchar(96) CHARACTER SET ascii PRIMARY KEY,
  revision bigint unsigned NOT NULL
) ENGINE=InnoDB;
DELETE FROM similarity_read_revisions WHERE scope = 'ready';

CREATE OR REPLACE TRIGGER pp_cache_files_insert
AFTER INSERT ON files FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('files', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_files_update
AFTER UPDATE ON files FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  SELECT 'files', 1 FROM DUAL WHERE NOT (
    BINARY OLD.id <=> BINARY NEW.id AND
    BINARY OLD.photo_id <=> BINARY NEW.photo_id AND
    BINARY OLD.photo_uid <=> BINARY NEW.photo_uid AND
    BINARY OLD.file_name <=> BINARY NEW.file_name AND
    BINARY OLD.file_uid <=> BINARY NEW.file_uid AND
    BINARY OLD.file_hash <=> BINARY NEW.file_hash AND
    BINARY OLD.media_type <=> BINARY NEW.media_type AND
    BINARY OLD.file_size <=> BINARY NEW.file_size AND
    BINARY OLD.file_height <=> BINARY NEW.file_height AND
    BINARY OLD.file_width <=> BINARY NEW.file_width AND
    BINARY OLD.file_mime <=> BINARY NEW.file_mime AND
    BINARY OLD.file_primary <=> BINARY NEW.file_primary AND
    BINARY OLD.file_root <=> BINARY NEW.file_root AND
    BINARY OLD.file_missing <=> BINARY NEW.file_missing AND
    BINARY OLD.file_sidecar <=> BINARY NEW.file_sidecar AND
    BINARY OLD.deleted_at <=> BINARY NEW.deleted_at)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_files_delete
AFTER DELETE ON files FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('files', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_photos_insert
AFTER INSERT ON photos FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('photos', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_photos_update
AFTER UPDATE ON photos FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  SELECT 'photos', 1 FROM DUAL WHERE NOT (
    BINARY OLD.id <=> BINARY NEW.id AND
    BINARY OLD.photo_uid <=> BINARY NEW.photo_uid AND
    BINARY OLD.photo_type <=> BINARY NEW.photo_type AND
    BINARY OLD.deleted_at <=> BINARY NEW.deleted_at)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_photos_delete
AFTER DELETE ON photos FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('photos', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_duplicates_insert
AFTER INSERT ON duplicates FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('duplicates', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_duplicates_update
AFTER UPDATE ON duplicates FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('duplicates', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_duplicates_delete
AFTER DELETE ON duplicates FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('duplicates', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_scans_insert
AFTER INSERT ON similarity_scans FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_scans', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_scans_update
AFTER UPDATE ON similarity_scans FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_scans', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_scans_delete
AFTER DELETE ON similarity_scans FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_scans', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_review_decisions_insert
AFTER INSERT ON similarity_review_decisions FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_review_decisions', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_review_decisions_update
AFTER UPDATE ON similarity_review_decisions FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_review_decisions', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_review_decisions_delete
AFTER DELETE ON similarity_review_decisions FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_review_decisions', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_distinct_pairs_insert
AFTER INSERT ON similarity_distinct_pairs FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_distinct_pairs', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_distinct_pairs_update
AFTER UPDATE ON similarity_distinct_pairs FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_distinct_pairs', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_distinct_pairs_delete
AFTER DELETE ON similarity_distinct_pairs FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_distinct_pairs', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_stack_members_insert
AFTER INSERT ON similarity_stack_members FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_stack_members', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_stack_members_update
AFTER UPDATE ON similarity_stack_members FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_stack_members', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_stack_members_delete
AFTER DELETE ON similarity_stack_members FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES ('similarity_stack_members', 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_prints_insert
AFTER INSERT ON similarity_prints FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES (CONCAT('print:', NEW.algorithm), 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_prints_update
AFTER UPDATE ON similarity_prints FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES (CONCAT('print:', NEW.algorithm), 1), (CONCAT('print:', OLD.algorithm), 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

CREATE OR REPLACE TRIGGER pp_cache_similarity_prints_delete
AFTER DELETE ON similarity_prints FOR EACH ROW
  INSERT INTO similarity_read_revisions (scope, revision)
  VALUES (CONCAT('print:', OLD.algorithm), 1)
  ON DUPLICATE KEY UPDATE revision = revision + 1;

INSERT INTO similarity_read_revisions (scope, revision) VALUES ('ready', UUID_SHORT());
