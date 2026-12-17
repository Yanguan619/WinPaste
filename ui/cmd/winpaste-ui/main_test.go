package main

import "testing"

func TestUpgradeQuitTargets(t *testing.T) {
	tests := []struct {
		name string
		args []string
		pid  int
		want bool
	}{
		{name: "matching pid", args: []string{"WinPaste.exe", "--quit-for-upgrade=1234"}, pid: 1234, want: true},
		{name: "other pid", args: []string{"--quit-for-upgrade=99"}, pid: 1234, want: false},
		{name: "normal launch", args: []string{"--minimized"}, pid: 1234, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := upgradeQuitTargets(tc.args, tc.pid); got != tc.want {
				t.Fatalf("upgradeQuitTargets(%v, %d) = %v, want %v", tc.args, tc.pid, got, tc.want)
			}
		})
	}
}
