package main

import (
	"net"
	"testing"
	"time"
)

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

func TestDefaultOptionsRespectDockerBridgeEnv(t *testing.T) {
	t.Setenv("DNFBRIDGE_CHANNEL_INFO_PATH", "")
	t.Setenv("DNFBRIDGE_CHANNEL_LISTEN", "")
	t.Setenv("DNFBRIDGE_GAME_LISTEN_HOST", "")
	base := defaultOptions()
	if base.channelPath != "data/dnf/channel_info.etc" || base.channelAddr != ":7001" || base.gameHost != "" {
		t.Fatalf("unexpected fallback defaults: %+v", base)
	}

	t.Setenv("DNFBRIDGE_CHANNEL_INFO_PATH", "data/dnf/channel.override.etc")
	t.Setenv("DNFBRIDGE_CHANNEL_LISTEN", "10.253.90.2:7001")
	t.Setenv("DNFBRIDGE_GAME_LISTEN_HOST", "10.253.90.2")
	dockerOpts := defaultOptions()
	if dockerOpts.channelPath != "data/dnf/channel.override.etc" {
		t.Fatalf("channelPath = %q, want data/dnf/channel.override.etc", dockerOpts.channelPath)
	}
	if dockerOpts.channelAddr != "10.253.90.2:7001" {
		t.Fatalf("channelAddr = %q, want 10.253.90.2:7001", dockerOpts.channelAddr)
	}
	if dockerOpts.gameHost != "10.253.90.2" {
		t.Fatalf("gameHost = %q, want 10.253.90.2", dockerOpts.gameHost)
	}
	if got := dialAddress(dockerOpts.channelAddr); got != "10.253.90.2:7001" {
		t.Fatalf("dialAddress(%q) = %q, want non-loopback container IP preserved", dockerOpts.channelAddr, got)
	}
}

func TestCheckListeningAddressesDialsExplicitBindHost(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if err := checkListeningAddresses([]string{ln.Addr().String()}, 2*time.Second); err != nil {
		t.Fatalf("expected bound address %s to succeed, got %v", ln.Addr().String(), err)
	}
}
