package plugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAccountResourceLifecycle(t *testing.T) {
	sandbox(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const provider = "resource-test"
	file, _ := filepath.Abs("testdata/resources/index.js")
	if _, err := Add(ctx, file); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(AuthPath())
	add := func(name string) string {
		t.Helper()
		key, err := Import(ctx, provider, map[string]any{"type": "oauth", "access": name, "accountId": name, "expires": time.Now().Add(time.Hour).UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	read := func(key string) string {
		t.Helper()
		u, err := AccountUsage(ctx, provider, key)
		if err != nil || u.Plan == "" {
			t.Fatalf("usage: %+v, %v", u, err)
		}
		return u.Plan
	}
	start := func(key string) string {
		t.Helper()
		if got := read(key); got != "none" {
			t.Fatalf("previous resource still active: %s", got)
		}
		if _, err := AccountAction(ctx, provider, key, "start"); err != nil {
			t.Fatal(err)
		}
		id := read(key)
		if id == "none" {
			t.Fatal("no resource after start")
		}
		return id
	}
	disposed := func(id string) {
		t.Helper()
		for {
			if _, err := os.Stat(filepath.Join(dir, "disposed-"+id)); err == nil {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("disposal not delivered")
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	a, b := add("alpha"), add("beta")
	first, other := start(a), start(b)
	Settle()
	if read(a) != first || read(b) != other || first == other {
		t.Fatal("resources did not survive host restart independently")
	}
	if err := os.WriteFile(filepath.Join(dir, "renew"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if read(b) != other {
		t.Fatal("refresh revoked the resource")
	}
	rows, err := AuthEntries()
	if err != nil || AuthExpires(rows[b]) < time.Now().Add(24*time.Hour).UnixMilli() {
		t.Fatal("fixture did not renew")
	}
	if k := add("alpha"); k != a {
		t.Fatal("did not settle into the old slot")
	}
	disposed(first)
	next := start(a)
	if next == first {
		t.Fatal("same sign-in resource reused")
	}
	if _, err := AccountAction(ctx, provider, a, "stop"); err != nil {
		t.Fatal(err)
	}
	disposed(next)
	last := start(a)
	Settle()
	if err := SignOut(ctx, provider, a); err != nil {
		t.Fatal(err)
	}
	if Running() {
		t.Fatal("offline sign-out started a plugin host")
	}
	if read(b) != other {
		t.Fatal("offline removal affected another account")
	}
	disposed(last)
	Settle()
	backup, err := os.ReadFile(AuthPath() + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AuthPath(), backup, 0o600); err != nil {
		t.Fatal(err)
	}
	if read(a) != "none" {
		t.Fatal("backup revived an old grant")
	}
	held := start(a)
	block := filepath.Join(dir, "hold-cleanup")
	if err := os.WriteFile(block, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	taken, err := Take(ctx, provider, []string{a})
	if err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, provider, a, taken[a]); err != nil {
		t.Fatal(err)
	}
	replacement := start(a)
	Settle()
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if read(a) != replacement {
		t.Fatal("pending cleanup retired a new grant")
	}
	disposed(held)
	if err := EditAuth(func(m map[string]json.RawMessage) (bool, error) {
		delete(m, a)
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	Settle()
	if err := SignOut(ctx, provider, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Providers(ctx); err != nil {
		t.Fatal(err)
	}
	disposed(replacement)
	disposed(other)
	key := add("gamma")
	// An interrupted action must not block a fresh one until the next
	// sweep. Expire just the reservation, without changing the clock.
	reserved, err := AccountAction(ctx, provider, key, "reserve")
	if err != nil {
		t.Fatal(err)
	}
	pending, err := filepath.Glob(filepath.Join(AuthPath()+".resources", "*."+reserved.Message+".pending"))
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending record: %v, %v", pending, err)
	}
	old := time.Now().Add(-3 * time.Minute)
	if err := os.Chtimes(pending[0], old, old); err != nil {
		t.Fatal(err)
	}
	id := start(key)
	disposed(reserved.Message)
	heldResult := make(chan error, 1)
	go func() {
		_, err := AccountAction(ctx, provider, key, "hold")
		heldResult <- err
	}()
	for {
		if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
			break
		}
		select {
		case err := <-heldResult:
			t.Fatalf("held request ended early: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	// A notification about a live record (e.g. a delayed create event)
	// must not cancel work while the same grant is still valid.
	files, err := filepath.Glob(filepath.Join(AuthPath()+".resources", "*."+id+".live"))
	if err != nil || len(files) != 1 {
		t.Fatalf("live record: %v, %v", files, err)
	}
	now := time.Now()
	if err := os.Chtimes(files[0], now, now); err != nil {
		t.Fatal(err)
	}
	if read(key) != id {
		t.Fatal("metadata change revoked the resource")
	}
	select {
	case err := <-heldResult:
		t.Fatalf("metadata change stopped a live request: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	// Keep disposal pending until sign-out returns and the same account
	// has a new resource. The deadline precedes the hook's 15s timeout.
	pause := filepath.Join(dir, "pause-"+id)
	if err := os.WriteFile(pause, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out, cancelOut := context.WithTimeout(ctx, 10*time.Second)
	defer cancelOut()
	if err := SignOut(out, provider, key); err != nil {
		t.Fatalf("sign-out with cleanup paused: %v", err)
	}
	if err := <-heldResult; err == nil || ctx.Err() != nil {
		t.Fatalf("request not invalidated by sign-out: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "published")); !os.IsNotExist(err) {
		t.Fatal("retired resource published a result")
	}
	waitFor(t, "cleanup to start", func() bool {
		_, err := os.Stat(filepath.Join(dir, "disposing-"+id))
		return err == nil
	})
	if saved, err := AuthEntries(); err != nil || saved[key] != nil {
		t.Fatalf("sign-out did not remove the account while cleanup was paused: %v", err)
	}
	key = add("gamma")
	fresh := start(key)
	if fresh == id {
		t.Fatal("reused a resource awaiting disposal")
	}
	if err := os.Remove(pause); err != nil {
		t.Fatal(err)
	}
	disposed(id)
	if read(key) != fresh {
		t.Fatal("late cleanup affected the new sign-in")
	}
	// Backup recovery may restore the account, never its resource.
	key = add("delta")
	id = start(key)
	Settle()
	saved, err := os.ReadFile(AuthPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AuthPath()+".bak", saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AuthPath(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Providers(ctx); err != nil {
		t.Fatal(err)
	}
	disposed(id)
}
