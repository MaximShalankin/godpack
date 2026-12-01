package main

// permission_watch_test.go — эвристика «диалог разрешения ещё в панели»
//; сам watcher требует tmux и проверяется live.

import "testing"

func TestPermissionDialogVisible(t *testing.T) {
	cases := []struct {
		content string
		want    bool
	}{
		{"Do you want to proceed?\n❯ 1. Yes\n  2. No", true},
		{"Do you want to allow this action?", true},
		{"⏺ Bash(printf 'two' > /tmp/x)\n❯", false}, // имя инструмента не диалог
		{"all quiet, thinking…", false},
	}
	for _, tc := range cases {
		if got := permissionDialogVisible(tc.content); got != tc.want {
			t.Errorf("permissionDialogVisible(%q)=%v, want %v", tc.content, got, tc.want)
		}
	}
}
