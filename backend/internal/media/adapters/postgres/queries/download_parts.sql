-- name: ListPackedParts :many
SELECT part_number,blob_key,bytes,expires_at FROM download_parts WHERE download_id=$1 ORDER BY part_number;

-- name: ListDownloadPartsForUser :many
SELECT dp.download_id,dp.part_number,dp.blob_key,dp.bytes,LEAST(dp.expires_at,d.expires_at)::timestamptz AS expires_at
FROM downloads d
JOIN download_parts dp ON dp.download_id=d.id
WHERE d.id=$1 AND d.user_id=$2
  AND d.status IN ('ready','ready_with_errors')
  AND d.expires_at>NOW() AND dp.expires_at>NOW()
ORDER BY dp.part_number;

-- name: MarkPartFetched :one
UPDATE download_parts dp
SET fetched_at=COALESCE(dp.fetched_at,NOW())
FROM downloads d
WHERE d.id=dp.download_id AND d.id=$1 AND d.user_id=$2
  AND d.status IN ('ready','ready_with_errors')
  AND d.expires_at>NOW() AND dp.expires_at>NOW()
  AND dp.part_number=$3
RETURNING dp.id;

-- name: ResetDownloadStatusPending :exec
UPDATE downloads SET status='pending' WHERE id=$1;

-- name: LockDownloadForRetry :one
SELECT status,(expires_at<=NOW())::boolean AS expired FROM downloads WHERE id=$1 AND user_id=$2 FOR UPDATE;

-- name: ResetFailedDownloadItems :many
UPDATE download_items SET state='pending',error='' WHERE download_id=$1 AND state='failed' RETURNING photo_id;

-- name: ListExpiredDownloadParts :many
SELECT dp.download_id,dp.part_number,dp.blob_key
FROM download_parts dp
JOIN downloads d ON d.id=dp.download_id
WHERE d.expires_at<=NOW()
   OR EXISTS (
	SELECT 1 FROM download_parts due
	WHERE due.download_id=d.id AND due.expires_at<=NOW()
   )
   OR (
	d.status IN ('ready','ready_with_errors')
	AND EXISTS (SELECT 1 FROM download_parts any_part WHERE any_part.download_id=d.id)
	AND NOT EXISTS (
		SELECT 1 FROM download_parts unfetched
		WHERE unfetched.download_id=d.id AND unfetched.fetched_at IS NULL
	)
   )
ORDER BY d.expires_at,dp.download_id,dp.part_number
LIMIT sqlc.arg(max_rows)::bigint;

-- name: DeleteDownloadPart :exec
DELETE FROM download_parts WHERE download_id=$1 AND part_number=$2;

-- name: MarkDownloadExpired :exec
UPDATE downloads d SET status='expired'
WHERE d.id=$1 AND d.status<>'expired'
  AND NOT EXISTS (SELECT 1 FROM download_parts dp WHERE dp.download_id=d.id);

-- name: MarkExpiredDownloads :exec
WITH expired AS (
	SELECT d.id
	FROM downloads d
	WHERE d.status<>'expired' AND d.expires_at<=NOW()
	  AND NOT EXISTS (SELECT 1 FROM download_parts dp WHERE dp.download_id=d.id)
	ORDER BY d.expires_at,d.id
	LIMIT sqlc.arg(max_rows)::bigint
)
UPDATE downloads d SET status='expired'
FROM expired e WHERE d.id=e.id;
