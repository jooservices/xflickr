package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jooservices/xflickr/internal/media/app"
	"github.com/jooservices/xflickr/internal/platform/db/dbtest"
)

const eligibilityOriginal = `[{"label":"Original","source":"https://cdn.example/account-original.jpg"}]`

// TestOriginalSourceFollowsTheEligibilityThatAdmittedThePhoto checks the SQL
// of OriginalURL on a real database: a photo whose sizes are confirmed only
// through the requesting user's Flickr account can be fetched for that user and
// for nobody else, and a public photo with confirmed shared sizes for everyone.
func TestOriginalSourceFollowsTheEligibilityThatAdmittedThePhoto(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run make test-integration to use the configured worktree database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := dbtest.Open(t, downloadIntegrationDatabase(t))
	base := time.Now().UnixNano()
	ownerID, otherID := base, base+1
	keyID, accountID, otherKeyID, otherAccountID := base+2, base+3, base+4, base+5
	accountPhoto, publicPhoto := base+6, base+7
	downloadOwner, downloadOther := base+8, base+9
	person := fmt.Sprintf("eligibility-%d", base)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, step := range []struct {
			query string
			arg   any
		}{
			{`DELETE FROM downloads WHERE id=ANY($1::bigint[])`, []int64{downloadOwner, downloadOther}},
			{`DELETE FROM photos WHERE id=ANY($1::bigint[])`, []int64{accountPhoto, publicPhoto}},
			{`DELETE FROM users WHERE id=ANY($1::bigint[])`, []int64{ownerID, otherID}},
			{`DELETE FROM people WHERE nsid=$1`, person},
		} {
			if _, err := pool.Exec(context.Background(), step.query, step.arg); err != nil {
				t.Errorf("cleanup %q: %v", step.query, err)
			}
		}
	})
	exec(`INSERT INTO people(nsid,username) VALUES($1,$1)`, person)
	for i, user := range []struct{ id, key, account int64 }{{ownerID, keyID, accountID}, {otherID, otherKeyID, otherAccountID}} {
		exec(`INSERT INTO users(id,email,password_hash,role) VALUES($1,$2,'not-used','user')`, user.id, fmt.Sprintf("eligibility-%d-%d@example.invalid", base, i))
		exec(`INSERT INTO api_keys(id,user_id,label,key_public,secret_sealed,per_hour_limit,per_second_limit,burst) VALUES($1,$2,'eligibility',$3,'{}',100,2,4)`, user.key, user.id, fmt.Sprintf("eligibility-%d", user.key))
		exec(`INSERT INTO flickr_accounts(id,user_id,key_id,nsid,username,token_sealed,secret_sealed) VALUES($1,$2,$3,$4,$5,'{}','{}')`, user.account, user.id, user.key, fmt.Sprintf("%s-%d", person, user.account), fmt.Sprintf("eligibility-%d", user.account))
	}
	lastUpdate := time.Now().UTC().Truncate(time.Microsecond)
	exec(`INSERT INTO photos(id,owner_nsid,last_update,visibility,sizes,sizes_status,raw,content_hash) VALUES($1,$2,$3,'friends','[]'::jsonb,'provisional','{}',decode(repeat('ab',32),'hex'))`, accountPhoto, person, lastUpdate)
	exec(`INSERT INTO photo_account_sizes(photo_id,account_id,photo_updated_at,photo_visibility,sizes,sizes_status,sizes_checked_at) VALUES($1,$2,$3,'friends',$4::jsonb,'confirmed',$3)`, accountPhoto, accountID, lastUpdate, eligibilityOriginal)
	exec(`INSERT INTO photos(id,owner_nsid,last_update,visibility,server,sizes,sizes_status,sizes_checked_at,raw,content_hash) VALUES($1,$2,$3,'public','1',$4::jsonb,'confirmed',$3,'{}',decode(repeat('ab',32),'hex'))`, publicPhoto, person, lastUpdate, `[{"label":"Original","source":"https://cdn.example/public-original.jpg"}]`)
	exec(`INSERT INTO downloads(id,user_id,kind,subject,status,expires_at) VALUES($1,$2,'tray','tray','pending',now()+interval '1 day'),($3,$4,'tray','tray','pending',now()+interval '1 day')`, downloadOwner, ownerID, downloadOther, otherID)

	source := OriginalSource{Pool: pool}
	if got, err := source.OriginalURL(ctx, downloadOwner, accountPhoto); err != nil || got != "https://cdn.example/account-original.jpg" {
		t.Fatalf("owner download of an account-confirmed photo = %q, %v", got, err)
	}
	if _, err := source.OriginalURL(ctx, downloadOther, accountPhoto); !errors.Is(err, app.ErrNoOriginalSize) {
		t.Fatalf("another user's download of the same photo = %v, want ErrNoOriginalSize", err)
	}
	for _, download := range []int64{downloadOwner, downloadOther} {
		if got, err := source.OriginalURL(ctx, download, publicPhoto); err != nil || got != "https://cdn.example/public-original.jpg" {
			t.Fatalf("download %d of a public confirmed photo = %q, %v", download, got, err)
		}
	}
	exec(`UPDATE photos SET last_update=last_update+interval '1 second' WHERE id=$1`, accountPhoto)
	if _, err := source.OriginalURL(ctx, downloadOwner, accountPhoto); !errors.Is(err, app.ErrNoOriginalSize) {
		t.Fatalf("stale account sizes = %v, want ErrNoOriginalSize", err)
	}
}

// TestOriginalsInUseKeepsTheBlobOfAnotherPendingDownload checks the SQL that
// stops one download from deleting a blob that a second download of the same
// photo is still going to pack.
func TestOriginalsInUseKeepsTheBlobOfAnotherPendingDownload(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run make test-integration to use the configured worktree database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := dbtest.Open(t, downloadIntegrationDatabase(t))
	base := time.Now().UnixNano()
	userID, first, second, photoID := base, base+1, base+2, base+3
	person := fmt.Sprintf("shared-blob-%d", base)
	key := fmt.Sprintf("originals/shared-%d", base)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, step := range []struct {
			query string
			arg   any
		}{
			{`DELETE FROM downloads WHERE id=ANY($1::bigint[])`, []int64{first, second}},
			{`DELETE FROM photos WHERE id=$1`, photoID},
			{`DELETE FROM users WHERE id=$1`, userID},
			{`DELETE FROM people WHERE nsid=$1`, person},
		} {
			if _, err := pool.Exec(context.Background(), step.query, step.arg); err != nil {
				t.Errorf("cleanup %q: %v", step.query, err)
			}
		}
	})
	exec(`INSERT INTO users(id,email,password_hash,role) VALUES($1,$2,'not-used','user')`, userID, fmt.Sprintf("shared-blob-%d@example.invalid", base))
	exec(`INSERT INTO people(nsid,username) VALUES($1,$1)`, person)
	exec(`INSERT INTO photos(id,owner_nsid,last_update,visibility,sizes,sizes_status,raw,content_hash) VALUES($1,$2,now(),'public','[]'::jsonb,'confirmed','{}',decode(repeat('ab',32),'hex'))`, photoID, person)
	for _, id := range []int64{first, second} {
		status := "ready"
		if id == second {
			status = "pending"
		}
		exec(`INSERT INTO downloads(id,user_id,kind,subject,status,expires_at) VALUES($1,$2,'tray','tray',$3,now()+interval '1 day')`, id, userID, status)
		var assetID int64
		if err := pool.QueryRow(ctx, `INSERT INTO assets(photo_id,size_label,sha256,bytes,blob_key,expires_at) VALUES($1,'original',decode(repeat('00',32),'hex'),10,$2,now()+interval '1 day') RETURNING id`, photoID, key).Scan(&assetID); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO download_items(download_id,photo_id,state,asset_id) VALUES($1,$2,'ready',$3)`, id, photoID, assetID)
	}
	repo := Downloads{Pool: pool}
	got, err := repo.OriginalsInUse(ctx, first, []string{key, "originals/other"})
	if err != nil || !reflect.DeepEqual(got, []string{key}) {
		t.Fatalf("OriginalsInUse while the second download is pending = %v, %v, want [%s]", got, err, key)
	}
	exec(`UPDATE downloads SET status='ready' WHERE id=$1`, second)
	if got, err := repo.OriginalsInUse(ctx, first, []string{key}); err != nil || len(got) != 0 {
		t.Fatalf("OriginalsInUse after the second download is packed = %v, %v, want none", got, err)
	}
}
