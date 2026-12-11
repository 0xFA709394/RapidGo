package auth_test

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/auth"
)

func TestLoginGuardFailurePolicy(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	mr.Close()
	closedGuard, _ := auth.NewLoginGuard(client, auth.LoginGuardOptions{})
	if err := closedGuard.Check(context.Background(), "user-42"); err == nil {
		t.Fatal("expected fail-closed Redis error")
	}
	openGuard, _ := auth.NewLoginGuard(client, auth.LoginGuardOptions{FailOpen: true})
	if err := openGuard.Check(context.Background(), "user-42"); err != nil {
		t.Fatal(err)
	}
	if err := openGuard.Fail(context.Background(), "user-42"); err != nil {
		t.Fatal(err)
	}
	if err := openGuard.Succeed(context.Background(), "user-42"); err != nil {
		t.Fatal(err)
	}
}
