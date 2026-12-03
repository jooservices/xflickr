-- name: FacetCallHours :many
SELECT (date_trunc('hour', called_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')::timestamptz AS hour,
       facet,
       count(*) AS calls,
       count(*) FILTER (WHERE outcome IN ('failure', 'throttled')) AS failures,
       count(*) FILTER (
           WHERE outcome = 'failure'
             AND (flickr_error_code = 1 OR
                  (flickr_error_code = 2 AND method <> 'flickr.photos.getSizes'))
       ) AS not_found_calls
FROM api_call_log
WHERE called_at >= sqlc.arg(since)::timestamptz
  AND method IS NOT NULL
  AND facet IS NOT NULL
  AND outcome IN ('success', 'failure', 'throttled')
GROUP BY 1, 2
ORDER BY 1 DESC, 2;
