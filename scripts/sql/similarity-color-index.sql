-- Optional MariaDB compact representation for photo colorhash. Stop the scanner
-- first and set @engine_version to fingerprintVersion() of the installed binary.
-- The loader rejects signatures belonging to another original or runtime.
CREATE TABLE IF NOT EXISTS similarity_color_index (
 generation varchar(40) NOT NULL,
 file_id bigint unsigned NOT NULL,
 file_uid varchar(42) NOT NULL,
 file_hash varchar(40) NOT NULL,
 code bigint unsigned NOT NULL,
 PRIMARY KEY (generation, file_id),
 UNIQUE KEY color_file (generation, file_uid)
) ENGINE=InnoDB;
INSERT INTO similarity_color_index (generation,file_id,file_uid,file_hash,code)
 SELECT s.generation, f.id, f.file_uid, f.file_hash,
        CONV(JSON_UNQUOTE(JSON_EXTRACT(p.data,'$[0][1][0]')),16,10)
 FROM similarity_scans s JOIN similarity_prints p ON p.algorithm=s.algorithm
 JOIN files f ON f.file_uid=p.file_uid JOIN photos t ON t.id=f.photo_id
 WHERE s.algorithm='colorhash' AND s.generation <> ''
 AND f.file_root='/' AND f.file_missing=FALSE AND f.file_sidecar=FALSE
 AND f.deleted_at IS NULL AND t.deleted_at IS NULL
 AND f.media_type IN ('image','raw') AND t.photo_type IN ('image','raw')
 AND p.revision=SHA2(CONCAT(@engine_version,f.file_hash),256)
 AND JSON_VALID(p.data) AND JSON_LENGTH(p.data)=1
 AND JSON_LENGTH(p.data,'$[0][1]')=1
 AND JSON_UNQUOTE(JSON_EXTRACT(p.data,'$[0][1][0]')) REGEXP '^[0-3][0-9a-f]{10}$'
 ORDER BY f.id;
