package config

import "testing"

//: резолв принципалов. Только чтение — конфиг не пишется.

func TestResolvePrincipalOwnerSynth(t *testing.T) {
	c := &Config{ChatID: 42, GroupID: -100}
	v := c.ResolvePrincipal("telegram", "-100", "42", "supergroup")
	if v.Principal.Role != RoleOwner || !v.IsAllowed() {
		t.Fatalf("owner synth: role=%q", v.Principal.Role)
	}
}

func TestResolvePrincipalObserverSynth(t *testing.T) {
	c := &Config{ChatID: 42, ObserverChatID: 777}
	v := c.ResolvePrincipal("telegram", "777", "999", "group")
	if v.Principal.Role != RoleObserver || v.IsAllowed() {
		t.Fatalf("observer synth: role=%q", v.Principal.Role)
	}
}

func TestResolvePrincipalDenyDefault(t *testing.T) {
	c := &Config{ChatID: 42}
	v := c.ResolvePrincipal("telegram", "-100", "999", "supergroup")
	if v.Principal.Role != RoleDeny || v.DenyKind != DenyPolite {
		t.Fatalf("group deny: role=%q kind=%q", v.Principal.Role, v.DenyKind)
	}
	v = c.ResolvePrincipal("telegram", "999", "999", "private")
	if v.DenyKind != DenySilent {
		t.Fatalf("private deny: kind=%q", v.DenyKind)
	}
}

func TestResolvePrincipalExplicit(t *testing.T) {
	c := &Config{ChatID: 42, Policy: PolicyConfig{Principals: []Principal{
		{Transport: "telegram", User: "1001", Role: RoleOperator},
		{Transport: "telegram", Channel: "-200", Role: RoleDeny},
	}}}
	if v := c.ResolvePrincipal("telegram", "-100", "1001", "supergroup"); v.Principal.Role != RoleOperator || !v.IsAllowed() {
		t.Fatalf("operator explicit: role=%q", v.Principal.Role)
	}
	// Явная deny-запись → polite даже в личке (известный принципал).
	if v := c.ResolvePrincipal("telegram", "-200", "42", "private"); v.Principal.Role != RoleDeny || v.DenyKind != DenyPolite {
		t.Fatalf("explicit deny: role=%q kind=%q", v.Principal.Role, v.DenyKind)
	}
	// First-match-wins: operator-запись раньше deny по каналу.
	if v := c.ResolvePrincipal("telegram", "-200", "1001", "group"); v.Principal.Role != RoleOperator {
		t.Fatalf("order: role=%q", v.Principal.Role)
	}
}

func TestResolvePrincipalEmptyUserChannelPost(t *testing.T) {
	// Канальные посты без From: user пуст → не совпадает с ChatID-синтезом
	// даже при числовом совпадении полей (риск §4.1 п.8).
	c := &Config{ChatID: 42}
	v := c.ResolvePrincipal("telegram", "-100", "", "channel")
	if v.Principal.Role != RoleDeny {
		t.Fatalf("channel post: role=%q", v.Principal.Role)
	}
}
