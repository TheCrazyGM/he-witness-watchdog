package service

import (
	"context"
	"testing"
)

func TestNewCheckerValidation(t *testing.T) {
	cases := []struct {
		manager string
		scope   string
		wantErr bool
	}{
		{"systemd", "user", false},
		{"systemd", "system", false},
		{"systemd", "", false},
		{"systemd", "bogus", true},
		{"pm2", "", false},
		{"docker", "", false},
		{"none", "", false},
		{"rpc", "", false},
		{"unknown", "", true},
	}

	for _, tc := range cases {
		chk, err := NewChecker(tc.manager, tc.scope, "")
		if tc.wantErr && err == nil {
			t.Errorf("NewChecker(%q, %q) expected error, got nil", tc.manager, tc.scope)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("NewChecker(%q, %q) unexpected error: %v", tc.manager, tc.scope, err)
		}
		if !tc.wantErr && chk == nil {
			t.Errorf("NewChecker(%q, %q) returned nil checker", tc.manager, tc.scope)
		}
	}
}

func TestNoopCheckerAlwaysActive(t *testing.T) {
	chk, err := NewChecker("none", "", "")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	active, err := chk.IsActive(context.Background(), "anything")
	if err != nil || !active {
		t.Fatalf("expected active=true, err=nil; got active=%v err=%v", active, err)
	}
}

func TestParsePM2JList(t *testing.T) {
	raw := []byte(`[PM2] Spawning PM2 daemon with pm2_home=/root/.pm2
[
  {"name": "enginenode", "pm2_env": {"status": "online"}},
  {"name": "otherapp", "pm2_env": {"status": "stopped"}}
]`)

	ok, err := ParsePM2JList(raw, "enginenode")
	if err != nil || !ok {
		t.Fatalf("expected enginenode online=true, got ok=%v err=%v", ok, err)
	}

	ok, err = ParsePM2JList(raw, "otherapp")
	if err != nil || ok {
		t.Fatalf("expected otherapp online=false, got ok=%v err=%v", ok, err)
	}

	ok, err = ParsePM2JList(raw, "missing")
	if err != nil || ok {
		t.Fatalf("expected missing online=false, got ok=%v err=%v", ok, err)
	}
}
