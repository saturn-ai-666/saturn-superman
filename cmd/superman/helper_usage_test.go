package main

import "testing"

// TestHelperUsage: `superman helper` ends a command line it cannot use with 2,
// as `superman devices` does: no subcommand, one it does not know, two phones
// where it takes one, and a flag `helper install` does not take. It used to
// quit 1, which a script reads as the command having run and failed, and the
// flag package's reason went out twice through main's catch-all. Each ends
// before helper reaches Xcode, so this builds nothing.
func TestHelperUsage(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"no-such-subcommand"},
		{"install", "one-phone", "another-phone"},
		{"install", "--no-such-flag"},
	} {
		if got := exitCode(runHelper(args)); got != 2 {
			t.Errorf("superman helper %v exits %d, want 2", args, got)
		}
	}
}
