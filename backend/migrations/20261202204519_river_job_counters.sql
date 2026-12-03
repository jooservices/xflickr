-- +goose Up
CREATE TABLE river_job_counters (
    queue TEXT NOT NULL,
    state river_job_state NOT NULL,
    shard SMALLINT NOT NULL,
    total BIGINT NOT NULL DEFAULT 0,
    photo_sizes BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (queue, state, shard)
);

CREATE TABLE queue_counter_state (
    id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    initialized BOOLEAN NOT NULL,
    reconciled_at TIMESTAMPTZ
);
INSERT INTO queue_counter_state (id,initialized)
SELECT TRUE,NOT EXISTS (SELECT 1 FROM work_items LIMIT 1)
            AND NOT EXISTS (SELECT 1 FROM river_job LIMIT 1);

CREATE TABLE river_job_completion_buckets (
    queue TEXT NOT NULL,
    second_at TIMESTAMPTZ NOT NULL,
    shard SMALLINT NOT NULL,
    total BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (queue, second_at, shard)
);
CREATE INDEX river_job_completion_buckets_second_idx ON river_job_completion_buckets (second_at);

-- +goose StatementBegin
CREATE FUNCTION update_river_job_counters() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO river_job_counters (queue,state,shard,total,photo_sizes)
        SELECT queue,state,(id % 64)::smallint,count(*),
               count(*) FILTER (WHERE args->>'kind'='photo.sizes')
        FROM new_rows GROUP BY 1,2,3 ORDER BY 1,2,3
        ON CONFLICT (queue,state,shard) DO UPDATE
        SET total=river_job_counters.total+EXCLUDED.total,
            photo_sizes=river_job_counters.photo_sizes+EXCLUDED.photo_sizes;
    ELSIF TG_OP = 'DELETE' THEN
        INSERT INTO river_job_counters (queue,state,shard,total,photo_sizes)
        SELECT queue,state,(id % 64)::smallint,-count(*),
               -count(*) FILTER (WHERE args->>'kind'='photo.sizes')
        FROM old_rows GROUP BY 1,2,3 ORDER BY 1,2,3
        ON CONFLICT (queue,state,shard) DO UPDATE
        SET total=river_job_counters.total+EXCLUDED.total,
            photo_sizes=river_job_counters.photo_sizes+EXCLUDED.photo_sizes;
    ELSE
        WITH changes AS (
            SELECT queue,state,(id % 64)::smallint AS shard,1::bigint AS total,
                   CASE WHEN args->>'kind'='photo.sizes' THEN 1::bigint ELSE 0::bigint END AS photo_sizes
            FROM new_rows
            UNION ALL
            SELECT queue,state,(id % 64)::smallint,-1::bigint,
                   CASE WHEN args->>'kind'='photo.sizes' THEN -1::bigint ELSE 0::bigint END
            FROM old_rows
        ), delta AS (
            SELECT queue,state,shard,sum(total) AS total,sum(photo_sizes) AS photo_sizes
            FROM changes GROUP BY 1,2,3
        )
        INSERT INTO river_job_counters (queue,state,shard,total,photo_sizes)
        SELECT queue,state,shard,total,photo_sizes FROM delta
        WHERE total<>0 OR photo_sizes<>0 ORDER BY queue,state,shard
        ON CONFLICT (queue,state,shard) DO UPDATE
        SET total=river_job_counters.total+EXCLUDED.total,
            photo_sizes=river_job_counters.photo_sizes+EXCLUDED.photo_sizes;
    END IF;
    RETURN NULL;
EXCEPTION WHEN OTHERS THEN
    RAISE WARNING 'river_job counter update failed; reconciliation required (SQLSTATE %)', SQLSTATE;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER river_job_counters_insert AFTER INSERT ON river_job
    REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION update_river_job_counters();
CREATE TRIGGER river_job_counters_update AFTER UPDATE ON river_job
    REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION update_river_job_counters();
CREATE TRIGGER river_job_counters_delete AFTER DELETE ON river_job
    REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION update_river_job_counters();

-- +goose StatementBegin
CREATE FUNCTION update_river_job_completion_buckets() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF OLD.state='completed' AND NEW.state='completed' AND OLD.queue=NEW.queue
           AND date_trunc('second',OLD.finalized_at)=date_trunc('second',NEW.finalized_at) THEN
            RETURN NULL;
        END IF;
    END IF;
    IF TG_OP <> 'INSERT' THEN
        IF OLD.state='completed' AND OLD.finalized_at>=now()-interval '2 minutes' THEN
            INSERT INTO river_job_completion_buckets (queue,second_at,shard,total)
            VALUES (OLD.queue,date_trunc('second',OLD.finalized_at),(OLD.id % 64)::smallint,-1)
            ON CONFLICT (queue,second_at,shard) DO UPDATE
            SET total=river_job_completion_buckets.total+EXCLUDED.total;
        END IF;
    END IF;
    IF TG_OP <> 'DELETE' THEN
        IF NEW.state='completed' AND NEW.finalized_at>=now()-interval '2 minutes' THEN
            INSERT INTO river_job_completion_buckets (queue,second_at,shard,total)
            VALUES (NEW.queue,date_trunc('second',NEW.finalized_at),(NEW.id % 64)::smallint,1)
            ON CONFLICT (queue,second_at,shard) DO UPDATE
            SET total=river_job_completion_buckets.total+EXCLUDED.total;
        END IF;
    END IF;
    RETURN NULL;
EXCEPTION WHEN OTHERS THEN
    RAISE WARNING 'river_job completion bucket update failed; reconciliation required (SQLSTATE %)', SQLSTATE;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER river_job_completion_buckets_insert AFTER INSERT ON river_job
    FOR EACH ROW WHEN (NEW.state='completed') EXECUTE FUNCTION update_river_job_completion_buckets();
CREATE TRIGGER river_job_completion_buckets_update AFTER UPDATE ON river_job
    FOR EACH ROW WHEN (OLD.state='completed' OR NEW.state='completed') EXECUTE FUNCTION update_river_job_completion_buckets();
CREATE TRIGGER river_job_completion_buckets_delete AFTER DELETE ON river_job
    FOR EACH ROW WHEN (OLD.state='completed') EXECUTE FUNCTION update_river_job_completion_buckets();

-- +goose Down
DROP TRIGGER river_job_completion_buckets_delete ON river_job;
DROP TRIGGER river_job_completion_buckets_update ON river_job;
DROP TRIGGER river_job_completion_buckets_insert ON river_job;
DROP FUNCTION update_river_job_completion_buckets();
DROP TABLE river_job_completion_buckets;
DROP TRIGGER river_job_counters_delete ON river_job;
DROP TRIGGER river_job_counters_update ON river_job;
DROP TRIGGER river_job_counters_insert ON river_job;
DROP FUNCTION update_river_job_counters();
DROP TABLE queue_counter_state;
DROP TABLE river_job_counters;
