-- name: LockWaitingDownloads :many
SELECT d.id FROM downloads d WHERE ($2::bigint=0 OR d.user_id=$2)
AND EXISTS (SELECT 1 FROM download_items di WHERE di.download_id=d.id AND di.photo_id=$1 AND di.state='waiting_sizes')
ORDER BY d.id FOR UPDATE;

-- name: ResolveWaitingItem :execrows
UPDATE download_items SET state=$3,error=$4 WHERE download_id=$1 AND photo_id=$2 AND state='waiting_sizes';

-- name: CountUnsettledItems :one
SELECT count(*) FROM download_items WHERE download_id=$1 AND state NOT IN ('ready','failed');
