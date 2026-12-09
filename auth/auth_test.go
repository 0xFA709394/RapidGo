package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
)

func TestCheckRequirements(t *testing.T) {
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{
		UserID:      "u1",
		Roles:       []string{"editor"},
		Permissions: []string{"order:read", "order:write"},
	})
	tests := []struct {
		name string
		req  auth.Requirement
		code int
	}{
		{name: "authenticated", code: errorsx.CodeOK},
		{name: "one matching role", req: auth.Requirement{Roles: []string{"admin", "editor"}}, code: errorsx.CodeOK},
		{name: "missing role", req: auth.Requirement{Roles: []string{"admin"}}, code: errorsx.CodeForbidden},
		{name: "all permissions", req: auth.Requirement{Permissions: []string{"order:read", "order:write"}}, code: errorsx.CodeOK},
		{name: "one missing permission", req: auth.Requirement{Permissions: []string{"order:read", "order:delete"}}, code: errorsx.CodeForbidden},
		{name: "any permission", req: auth.Requirement{AnyPermissions: []string{"order:delete", "order:read"}}, code: errorsx.CodeOK},
		{name: "none of any permission", req: auth.Requirement{AnyPermissions: []string{"order:delete", "order:refund"}}, code: errorsx.CodeForbidden},
		{name: "groups are anded", req: auth.Requirement{Roles: []string{"admin"}, Permissions: []string{"order:read"}}, code: errorsx.CodeForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := auth.Check(ctx, tt.req)
			if tt.code == errorsx.CodeOK {
				if err != nil {
					t.Fatalf("Check() error = %v", err)
				}
				return
			}
			if errorsx.From(err).Code != tt.code {
				t.Fatalf("Check() error = %v, want code %d", err, tt.code)
			}
		})
	}
}

func TestCheckWildcardAndUnauthenticated(t *testing.T) {
	err := auth.Check(context.Background(), auth.Requirement{})
	if errorsx.From(err).Code != errorsx.CodeUnauthorized {
		t.Fatalf("unauthenticated error = %v", err)
	}
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{
		Roles:       []string{auth.Wildcard},
		Permissions: []string{auth.Wildcard},
	})
	req := auth.Requirement{
		Roles:          []string{"super-admin"},
		Permissions:    []string{"order:delete", "user:delete"},
		AnyPermissions: []string{"audit:read"},
	}
	if err := auth.Check(ctx, req); err != nil {
		t.Fatalf("wildcard Check() error = %v", err)
	}
}

func TestSignAndParseToken(t *testing.T) {
	claims := auth.NewClaims("rapidgo", "u42", []string{"admin"}, []string{"order:read"}, time.Hour)
	token, err := auth.SignToken("secret", claims)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := auth.ParseToken("secret", token)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.UserID != "u42" || parsed.Subject != "u42" || len(parsed.Roles) != 1 || parsed.Roles[0] != "admin" {
		t.Fatalf("parsed claims = %#v", parsed)
	}
	if _, err := auth.ParseToken("wrong", token); err == nil {
		t.Fatal("expected wrong-secret error")
	}

	expired := auth.NewClaims("rapidgo", "u42", nil, nil, -time.Hour)
	token, err = auth.SignToken("secret", expired)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.ParseToken("secret", token); err == nil {
		t.Fatal("expected expired-token error")
	}
}
