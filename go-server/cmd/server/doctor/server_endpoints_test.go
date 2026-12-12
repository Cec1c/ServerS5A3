package main

import "testing"

func TestServerRolesStillRequireDistinctEndpoints(t *testing.T) {
	if err := checkDistinctRoleEndpoints("127.0.0.1:18110", "127.0.0.1:18111"); err != nil {
		t.Fatal(err)
	}
	if err := checkDistinctRoleEndpoints("127.0.0.1:18110", "127.0.0.1:018110"); err == nil {
		t.Fatal("channel and admin share a listening endpoint")
	}
}

func TestValidateMySQLIdentityAllowsLeastPrivilegeDockerUser(t *testing.T) {
	for _, user := range []string{"dnf@%", "dnf@10.253.90.2", "root@localhost"} {
		if err := validateMySQLIdentity("dnf_local", "dnf_local", user); err != nil {
			t.Fatalf("expected user %q to pass identity check, got %v", user, err)
		}
	}
	if err := validateMySQLIdentity("other_db", "dnf_local", "dnf@%"); err == nil {
		t.Fatal("expected mismatched database to fail")
	}
	if err := validateMySQLIdentity("dnf_local", "dnf_local", "   "); err == nil {
		t.Fatal("expected empty mysql user to fail")
	}
}
