-- +goose Up
-- Block work_item writers while changing the counter key and rebuilding its
-- small aggregate. This keeps old and new trigger versions from interleaving.
LOCK TABLE work_items IN SHARE ROW EXCLUSIVE MODE;
ALTER TABLE work_item_counters ADD COLUMN kind TEXT;
TRUNCATE work_item_counters;
ALTER TABLE work_item_counters ALTER COLUMN kind SET NOT NULL;
ALTER TABLE work_item_counters DROP CONSTRAINT work_item_counters_pkey;
ALTER TABLE work_item_counters ADD PRIMARY KEY (user_id,state,lane,kind,shard);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION update_work_item_counters() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO work_item_counters (user_id,state,lane,kind,shard,total,keyless_pending,credential_failures)
        SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END,kind,
               (id % 64)::smallint,count(*),count(*) FILTER (WHERE state='pending' AND key_id IS NULL),
               count(*) FILTER (WHERE
                   (state='pending' AND last_error='credential_decryption_unavailable') OR
                   (state='failed' AND last_error LIKE '%crypto: authentication failed%'))
        FROM new_rows GROUP BY 1,2,3,4,5 ORDER BY 1,2,3,4,5
        ON CONFLICT (user_id,state,lane,kind,shard) DO UPDATE
        SET total=work_item_counters.total+EXCLUDED.total,
            keyless_pending=work_item_counters.keyless_pending+EXCLUDED.keyless_pending,
            credential_failures=work_item_counters.credential_failures+EXCLUDED.credential_failures;
    ELSIF TG_OP = 'DELETE' THEN
        INSERT INTO work_item_counters (user_id,state,lane,kind,shard,total,keyless_pending,credential_failures)
        SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END,kind,
               (id % 64)::smallint,-count(*),-count(*) FILTER (WHERE state='pending' AND key_id IS NULL),
               -count(*) FILTER (WHERE
                   (state='pending' AND last_error='credential_decryption_unavailable') OR
                   (state='failed' AND last_error LIKE '%crypto: authentication failed%'))
        FROM old_rows GROUP BY 1,2,3,4,5 ORDER BY 1,2,3,4,5
        ON CONFLICT (user_id,state,lane,kind,shard) DO UPDATE
        SET total=work_item_counters.total+EXCLUDED.total,
            keyless_pending=work_item_counters.keyless_pending+EXCLUDED.keyless_pending,
            credential_failures=work_item_counters.credential_failures+EXCLUDED.credential_failures;
    ELSE
        WITH changes AS (
            SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END AS lane,kind,
                   (id % 64)::smallint AS shard,1::bigint AS total,
                   CASE WHEN state='pending' AND key_id IS NULL THEN 1::bigint ELSE 0::bigint END AS keyless_pending,
                   CASE WHEN (state='pending' AND last_error='credential_decryption_unavailable') OR
                             (state='failed' AND last_error LIKE '%crypto: authentication failed%')
                        THEN 1::bigint ELSE 0::bigint END AS credential_failures
            FROM new_rows
            UNION ALL
            SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END,kind,
                   (id % 64)::smallint,-1::bigint,
                   CASE WHEN state='pending' AND key_id IS NULL THEN -1::bigint ELSE 0::bigint END,
                   CASE WHEN (state='pending' AND last_error='credential_decryption_unavailable') OR
                             (state='failed' AND last_error LIKE '%crypto: authentication failed%')
                        THEN -1::bigint ELSE 0::bigint END
            FROM old_rows
        ), delta AS (
            SELECT user_id,state,lane,kind,shard,sum(total) AS total,
                   sum(keyless_pending) AS keyless_pending,
                   sum(credential_failures) AS credential_failures
            FROM changes GROUP BY 1,2,3,4,5
        )
        INSERT INTO work_item_counters (user_id,state,lane,kind,shard,total,keyless_pending,credential_failures)
        SELECT user_id,state,lane,kind,shard,total,keyless_pending,credential_failures FROM delta
        WHERE total<>0 OR keyless_pending<>0 OR credential_failures<>0 ORDER BY user_id,state,lane,kind,shard
        ON CONFLICT (user_id,state,lane,kind,shard) DO UPDATE
        SET total=work_item_counters.total+EXCLUDED.total,
            keyless_pending=work_item_counters.keyless_pending+EXCLUDED.keyless_pending,
            credential_failures=work_item_counters.credential_failures+EXCLUDED.credential_failures;
    END IF;
    RETURN NULL;
EXCEPTION WHEN OTHERS THEN
    RAISE WARNING 'work_item counter update failed; reconciliation required (SQLSTATE %)', SQLSTATE;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

INSERT INTO work_item_counters (user_id,state,lane,kind,shard,total,keyless_pending,credential_failures)
SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END,
       kind,(id % 64)::smallint,count(*),
       count(*) FILTER (WHERE state='pending' AND key_id IS NULL),
       count(*) FILTER (WHERE
           (state='pending' AND last_error='credential_decryption_unavailable') OR
           (state='failed' AND last_error LIKE '%crypto: authentication failed%'))
FROM work_items GROUP BY 1,2,3,4,5;

-- +goose Down
LOCK TABLE work_items IN SHARE ROW EXCLUSIVE MODE;
TRUNCATE work_item_counters;
ALTER TABLE work_item_counters DROP CONSTRAINT work_item_counters_pkey;
ALTER TABLE work_item_counters DROP COLUMN kind;
ALTER TABLE work_item_counters ADD PRIMARY KEY (user_id,state,lane,shard);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION update_work_item_counters() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO work_item_counters (user_id,state,lane,shard,total,keyless_pending,credential_failures)
        SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END,
               (id % 64)::smallint,count(*),count(*) FILTER (WHERE state='pending' AND key_id IS NULL),
               count(*) FILTER (WHERE
                   (state='pending' AND last_error='credential_decryption_unavailable') OR
                   (state='failed' AND last_error LIKE '%crypto: authentication failed%'))
        FROM new_rows GROUP BY 1,2,3,4 ORDER BY 1,2,3,4
        ON CONFLICT (user_id,state,lane,shard) DO UPDATE
        SET total=work_item_counters.total+EXCLUDED.total,
            keyless_pending=work_item_counters.keyless_pending+EXCLUDED.keyless_pending,
            credential_failures=work_item_counters.credential_failures+EXCLUDED.credential_failures;
    ELSIF TG_OP = 'DELETE' THEN
        INSERT INTO work_item_counters (user_id,state,lane,shard,total,keyless_pending,credential_failures)
        SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END,
               (id % 64)::smallint,-count(*),-count(*) FILTER (WHERE state='pending' AND key_id IS NULL),
               -count(*) FILTER (WHERE
                   (state='pending' AND last_error='credential_decryption_unavailable') OR
                   (state='failed' AND last_error LIKE '%crypto: authentication failed%'))
        FROM old_rows GROUP BY 1,2,3,4 ORDER BY 1,2,3,4
        ON CONFLICT (user_id,state,lane,shard) DO UPDATE
        SET total=work_item_counters.total+EXCLUDED.total,
            keyless_pending=work_item_counters.keyless_pending+EXCLUDED.keyless_pending,
            credential_failures=work_item_counters.credential_failures+EXCLUDED.credential_failures;
    ELSE
        WITH changes AS (
            SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END AS lane,
                   (id % 64)::smallint AS shard,1::bigint AS total,
                   CASE WHEN state='pending' AND key_id IS NULL THEN 1::bigint ELSE 0::bigint END AS keyless_pending,
                   CASE WHEN (state='pending' AND last_error='credential_decryption_unavailable') OR
                             (state='failed' AND last_error LIKE '%crypto: authentication failed%')
                        THEN 1::bigint ELSE 0::bigint END AS credential_failures
            FROM new_rows
            UNION ALL
            SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END,
                   (id % 64)::smallint,-1::bigint,
                   CASE WHEN state='pending' AND key_id IS NULL THEN -1::bigint ELSE 0::bigint END,
                   CASE WHEN (state='pending' AND last_error='credential_decryption_unavailable') OR
                             (state='failed' AND last_error LIKE '%crypto: authentication failed%')
                        THEN -1::bigint ELSE 0::bigint END
            FROM old_rows
        ), delta AS (
            SELECT user_id,state,lane,shard,sum(total) AS total,
                   sum(keyless_pending) AS keyless_pending,
                   sum(credential_failures) AS credential_failures
            FROM changes GROUP BY 1,2,3,4
        )
        INSERT INTO work_item_counters (user_id,state,lane,shard,total,keyless_pending,credential_failures)
        SELECT user_id,state,lane,shard,total,keyless_pending,credential_failures FROM delta
        WHERE total<>0 OR keyless_pending<>0 OR credential_failures<>0 ORDER BY user_id,state,lane,shard
        ON CONFLICT (user_id,state,lane,shard) DO UPDATE
        SET total=work_item_counters.total+EXCLUDED.total,
            keyless_pending=work_item_counters.keyless_pending+EXCLUDED.keyless_pending,
            credential_failures=work_item_counters.credential_failures+EXCLUDED.credential_failures;
    END IF;
    RETURN NULL;
EXCEPTION WHEN OTHERS THEN
    RAISE WARNING 'work_item counter update failed; reconciliation required (SQLSTATE %)', SQLSTATE;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

INSERT INTO work_item_counters (user_id,state,lane,shard,total,keyless_pending,credential_failures)
SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END,
       (id % 64)::smallint,count(*),
       count(*) FILTER (WHERE state='pending' AND key_id IS NULL),
       count(*) FILTER (WHERE
           (state='pending' AND last_error='credential_decryption_unavailable') OR
           (state='failed' AND last_error LIKE '%crypto: authentication failed%'))
FROM work_items GROUP BY 1,2,3,4;
