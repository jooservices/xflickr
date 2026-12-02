-- +goose Up
INSERT INTO app_settings (key, value, user_overridable, min, max) VALUES
    ('catalog.write_batch_size', '500'::jsonb, FALSE, 1, 500),
    ('catalog.observation_cache_size', '20000'::jsonb, FALSE, 0, 100000),
    ('catalog.observation_cache_ttl', '600'::jsonb, FALSE, 1, 3600);

-- +goose Down
DELETE FROM app_settings WHERE key IN (
    'catalog.write_batch_size',
    'catalog.observation_cache_size',
    'catalog.observation_cache_ttl'
);
