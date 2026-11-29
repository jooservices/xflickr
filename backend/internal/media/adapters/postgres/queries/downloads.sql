-- name: GetDownloadZipTTLHours :one
SELECT p.zip_ttl_hours FROM downloads d JOIN users u ON u.id=d.user_id JOIN plans p ON p.id=u.plan_id WHERE d.id=$1;

-- name: ListDownloadPackItems :many
SELECT di.photo_id, ('photo-'||di.photo_id::text||'-'||COALESCE(a.size_label,'original'))::text AS name, COALESCE(a.blob_key,'')::text AS blob_key, COALESCE(a.bytes,0)::bigint AS bytes, COALESCE(encode(a.sha256,'hex'),'')::text AS sha256, di.error, di.state::text AS state FROM download_items di LEFT JOIN assets a ON a.id=di.asset_id WHERE di.download_id=$1 ORDER BY di.photo_id;

-- name: IsDownloadPacked :one
SELECT d.status IN ('ready','ready_with_errors') FROM downloads d WHERE d.id=$1;

-- name: ListPackedOriginalKeys :many
SELECT a.blob_key FROM download_items di JOIN assets a ON a.id=di.asset_id WHERE di.download_id=$1 AND di.state='ready' AND a.blob_key<>'' ORDER BY di.photo_id;

-- name: ListOriginalsInUse :many
SELECT DISTINCT a.blob_key FROM assets a JOIN download_items di ON di.asset_id=a.id JOIN downloads d ON d.id=di.download_id WHERE a.blob_key=ANY($2::text[]) AND d.id<>$1 AND d.status='pending' AND di.state='ready';

-- name: LockDownload :one
SELECT id FROM downloads WHERE id=$1 FOR UPDATE;

-- name: SettleDownloadItem :execrows
UPDATE download_items SET state=$3,asset_id=$4,error=$5 WHERE download_id=$1 AND photo_id=$2 AND state NOT IN ('ready','failed');

-- name: GetDownloadProgress :one
SELECT user_id,(SELECT count(*) FROM download_items i WHERE i.download_id=$1)::bigint AS total,(SELECT count(*) FROM download_items i WHERE i.download_id=$1 AND i.state IN ('ready','failed'))::bigint AS settled FROM downloads WHERE id=$1;

-- name: UpsertDownloadPart :exec
INSERT INTO download_parts(download_id,part_number,blob_key,bytes,expires_at) VALUES($1,$2,$3,$4,$5) ON CONFLICT(download_id,part_number) DO UPDATE SET blob_key=EXCLUDED.blob_key,bytes=EXCLUDED.bytes,expires_at=EXCLUDED.expires_at;

-- name: DeleteStaleDownloadParts :exec
DELETE FROM download_parts WHERE download_id=$1 AND NOT (part_number = ANY($2::int[]));

-- name: SetDownloadStatus :one
UPDATE downloads SET status=$2 WHERE id=$1 RETURNING user_id;

-- name: InsertDownload :one
INSERT INTO downloads(user_id,kind,subject,status,created_at,expires_at) VALUES($1,$2,$3,'pending',$4,$5) RETURNING id;

-- name: FindUserFlickrKey :one
SELECT fa.key_id FROM flickr_accounts fa JOIN api_keys k ON k.id=fa.key_id WHERE fa.user_id=$1 AND fa.status='ok' AND k.status='valid' ORDER BY fa.id LIMIT 1;
