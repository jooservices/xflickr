# One-time entity work cleanup

Run `xflickr cleanup-entity-work --batch-size 500` with the database
configuration for the intended environment. The command makes no Flickr calls
and does not start workers. It returns JSON with `work_items_cancelled`,
`river_jobs_cancelled`, `photo_jobs_cancelled` (included in the River count), and
`batches`. A repeat run reports zero cancellations when no new work became
eligible.

The command cancels pending, ready and waiting work items whose person subject
has a global `gone` marker, provided no matching River job is still running.
It also cancels queued `photo.sizes` and
`photo.facet` River jobs for tombstoned photos or photos owned by a gone
person. It leaves running jobs to their existing worker-side suppression
checks. Caller-specific restrictions are not treated as global absence: a
different key or a later recheck may be allowed.
When a queued `photo.sizes` job is cancelled, the same transaction publishes
an unavailable-sizes event. The media consumer uses it to settle downloads
waiting for that photo; the consumer must be running for the download status
to advance.
Failed work items are outside this one-time pending-work cleanup; a later
requeue still passes through the normal suppression check.

Each transaction selects at most `--batch-size` candidate work items or photo
jobs (1–500); it also locks any queued River jobs linked to the selected work
items. The lock wait is 500 ms. On a lock error, the command exits with the counts already
committed; rerun it to finish the remaining work. Cancelled work items stay in
the database with `state='cancelled'` and `last_error='entity gone'` for audit.
