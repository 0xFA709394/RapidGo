package auth_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/auth"
)

func TestStaticAPIKeyStoreRotation(t *testing.T) {
	store, err := auth.NewStaticAPIKeyStore(nil)
	if err != nil {
		t.Fatal(err)
	}
	authenticate := store.Authenticator()
	if _, err := authenticate(context.Background(), "missing"); !errors.Is(err, auth.ErrInvalidAPIKey) {
		t.Fatalf("empty store error = %v", err)
	}
	if err := store.Put("old-key", auth.StaticAPIKey{Principal: auth.Principal{UserID: "old-service"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Put("new-key", auth.StaticAPIKey{
		Principal: auth.Principal{UserID: "new-service", Permissions: []string{"order:read"}},
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	store.Revoke("old-key")
	store.Revoke("old-key")
	if _, err := authenticate(context.Background(), "old-key"); !errors.Is(err, auth.ErrInvalidAPIKey) {
		t.Fatalf("revoked key error = %v", err)
	}
	principal, err := authenticate(context.Background(), "new-key")
	if err != nil || principal.UserID != "new-service" {
		t.Fatalf("rotated key = %#v, %v", principal, err)
	}

	if err := store.Put("new-key", auth.StaticAPIKey{
		Principal: auth.Principal{UserID: "replacement"}, ExpiresAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := authenticate(context.Background(), "new-key"); !errors.Is(err, auth.ErrInvalidAPIKey) {
		t.Fatalf("replacement expiration error = %v", err)
	}
	if err := store.Put("", auth.StaticAPIKey{}); err == nil {
		t.Fatal("expected empty key error")
	}
	if err := store.Put("empty-user", auth.StaticAPIKey{}); err == nil {
		t.Fatal("expected empty principal user ID error")
	}
}

func TestStaticAPIKeyStoreConcurrentRotation(t *testing.T) {
	store, err := auth.NewStaticAPIKeyStore(map[string]auth.StaticAPIKey{
		"key-0": {Principal: auth.Principal{UserID: "service-0"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	const workers = 12
	const iterations = 100
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			for n := 0; n < iterations; n++ {
				key := fmt.Sprintf("key-%d", n%4)
				switch worker % 3 {
				case 0:
					if err := store.Put(key, auth.StaticAPIKey{Principal: auth.Principal{UserID: key}}); err != nil {
						errs <- err
						return
					}
				case 1:
					store.Revoke(key)
				default:
					_, err := store.Authenticate(context.Background(), key)
					if err != nil && !errors.Is(err, auth.ErrInvalidAPIKey) {
						errs <- err
						return
					}
				}
			}
			errs <- nil
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}
