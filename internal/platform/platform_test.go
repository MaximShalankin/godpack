package platform

import "testing"

// Р2.7: Status-контур не паникует и даёт согласованный результат на
// любой платформе (здесь — darwin/launchd). Установка не тестируется:
// она меняет систему.
func TestDetectAndCurrentCoherent(t *testing.T) {
	m := Detect()
	if m != Launchd && m != Systemd {
		t.Fatalf("Detect returned unknown manager %q", m)
	}
	st := Current()
	if st.Manager != m {
		t.Errorf("Current manager %q != Detect %q", st.Manager, m)
	}
	if !st.Installed && st.Running {
		t.Error("running without installed is incoherent")
	}
	if st.Installed && st.StartHint == "" {
		t.Error("installed must carry a start hint")
	}
	if !st.Installed && st.InstallHint == "" {
		t.Error("not-installed must carry an install hint")
	}
}
