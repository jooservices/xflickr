-- +goose Up
CREATE TABLE photo_facet_progress (
    photo_id BIGINT NOT NULL REFERENCES photos (id) ON DELETE CASCADE,
    facet TEXT NOT NULL CHECK (facet IN ('comments', 'photo_favorites')),
    photo_updated_at TIMESTAMPTZ NOT NULL,
    page_size INTEGER NOT NULL CHECK (page_size > 0),
    next_page INTEGER NOT NULL CHECK (next_page > 1),
    data JSONB NOT NULL,
    saved_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (photo_id, facet)
);

INSERT INTO app_settings (key, value, user_overridable, min, max) VALUES
    ('photo_facet_max_pages', '200'::jsonb, FALSE, 1, 10000),
    ('photo_facet_page_size', '50'::jsonb, FALSE, 1, 50);

-- +goose Down
DELETE FROM app_settings WHERE key IN ('photo_facet_max_pages', 'photo_facet_page_size');
DROP TABLE photo_facet_progress;
