package main

// permission_keys_test.go — дефолтные клавиши диалога разрешения:
// live-проверка 2026-11-10 показала 1=Yes, 4=No (3=auto mode).

import "testing"

func TestPermissionKeysDefault(t *testing.T) {
	t.Setenv("GODPACK_PERMISSION_ALLOW_KEY", "")
	t.Setenv("GODPACK_PERMISSION_DENY_KEY", "")
	if got := permissionAllowKey(); got != "1" {
		t.Fatalf("allow=%q", got)
	}
	if got := permissionDenyKey(); got != "4" {
		t.Fatalf("deny=%q (3 — auto mode, не запрет)", got)
	}
}
