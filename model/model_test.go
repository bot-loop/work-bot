package model

import (
	"errors"
	"testing"
)

func TestScopeAllow(t *testing.T) {
	inside := Ref{Provider: "inside", Name: "m"}
	outside := Ref{Provider: "outside", Name: "m"}
	internal := []string{"inside"}
	tests := []struct {
		name        string
		scope       Scope
		ref         Ref
		ok, refused bool // refused는 ErrScope인지
	}{
		{"internal", Scope{DataScope: "internal"}, outside, true, false},
		{"customer_inside", Scope{DataScope: "customer", Internal: internal}, inside, true, false},
		{"customer_outside", Scope{DataScope: "customer", Internal: internal}, outside, false, true},
		{"customer_no_list", Scope{DataScope: "customer"}, inside, false, true},
		{"empty_scope", Scope{Internal: internal}, inside, false, true},
		{"unknown_scope", Scope{DataScope: "public", Internal: internal}, inside, false, true},
		{"no_provider", Scope{DataScope: "internal"}, Ref{Name: "m"}, false, false},
		{"no_name", Scope{DataScope: "internal"}, Ref{Provider: "inside"}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.scope.Allow(tt.ref)
			if (err == nil) != tt.ok || errors.Is(err, ErrScope) != tt.refused {
				t.Errorf("Allow = %v", err)
			}
		})
	}
}
