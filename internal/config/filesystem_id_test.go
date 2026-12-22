package config

import "testing"

// An alias and an omitted user name the same filesystem once OpenSSH
// resolves them; without a resolver the configured values are used.
func TestFilesystemID(t *testing.T) {
	resolve := func(host string, port int, user, jump string) (string, string, string, int, bool) {
		if user == "" {
			user = "me"
		}
		return user, "login1.example.org", "", 22, true
	}
	a := TargetConfig{SSH: &SSHTargetConfig{Host: "hpc"}}
	b := TargetConfig{SSH: &SSHTargetConfig{Host: "hpc", User: "me", Port: 22}}
	x, oldX := a.FilesystemIDs("c", resolve, nil)
	y, oldY := b.FilesystemIDs("c", resolve, nil)
	if x != y || x != "ssh:me@login1.example.org:22" || len(oldX) != 0 || len(oldY) != 0 {
		t.Fatalf("%q vs %q", x, y)
	}
	if got, _ := b.FilesystemIDs("c", nil, nil); got != "ssh:me@hpc:22" {
		t.Fatalf("unresolved = %q", got)
	}
	if got, _ := (TargetConfig{}).FilesystemIDs("c1", resolve, nil); got != "local:c1" {
		t.Fatalf("local = %q", got)
	}
}
