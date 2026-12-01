package transport

// dispatcher_test.go — юнит-матрица вердиктов гейта:
// все роли × все kind. Резолвер фейковый — семантика config проверяется
// его собственными тестами (policy_test.go); здесь — маппинг
// вердикт → Decision (эффекты адаптера).

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
)

func verdict(role, denyKind string) config.Verdict {
	return config.Verdict{
		Principal: config.Principal{Transport: "telegram", Role: role},
		DenyKind:  denyKind,
	}
}

func TestDispatchMatrix(t *testing.T) {
	// Фейковый read-only allowlist: как operatorCommandAllowed, но
	// локальный (пакет transport не зависит от реестра команд).
	allowStats := func(text string) bool { return text == "/stats" }
	denyAll := Dispatcher{} // OperatorAllowed == nil
	allow := Dispatcher{OperatorAllowed: allowStats}

	cases := []struct {
		name string
		d    Dispatcher
		m    Message
		res  config.Verdict
		want Decision
	}{
		{
			name: "self: молча, без аудита (любой транспорт/kind)",
			m:    Message{Self: true, Kind: KindText},
			res:  verdict(config.RoleOwner, ""),
			want: Decision{Self: true},
		},
		{
			name: "deny-silent text",
			m:    Message{Kind: KindText},
			res:  verdict(config.RoleDeny, config.DenySilent),
			want: Decision{Verdict: verdict(config.RoleDeny, config.DenySilent), AuditDeny: true},
		},
		{
			name: "deny-polite text",
			m:    Message{Kind: KindText},
			res:  verdict(config.RoleDeny, config.DenyPolite),
			want: Decision{Verdict: verdict(config.RoleDeny, config.DenyPolite), AuditDeny: true, Polite: true},
		},
		{
			name: "deny-polite callback: polite тоже (бит-в-бит)",
			m:    Message{Kind: KindCallback, Callback: &Callback{Data: "x"}},
			res:  verdict(config.RoleDeny, config.DenyPolite),
			want: Decision{Verdict: verdict(config.RoleDeny, config.DenyPolite), AuditDeny: true, Polite: true},
		},
		{
			name: "observer text: аудит и тишина",
			m:    Message{Kind: KindText},
			res:  verdict(config.RoleObserver, ""),
			want: Decision{Verdict: verdict(config.RoleObserver, ""), AuditObserve: true},
		},
		{
			name: "operator: read-only команда проходит",
			d:    allow,
			m:    Message{Kind: KindText, Text: "/stats"},
			res:  verdict(config.RoleOperator, ""),
			want: Decision{Verdict: verdict(config.RoleOperator, ""), Deliver: true},
		},
		{
			name: "operator: не-команда → аудит + polite",
			d:    allow,
			m:    Message{Kind: KindText, Text: "запиши в сессию"},
			res:  verdict(config.RoleOperator, ""),
			want: Decision{Verdict: verdict(config.RoleOperator, ""), AuditDeny: true, Polite: true},
		},
		{
			name: "operator: вложение → аудит + polite",
			d:    allow,
			m:    Message{Kind: KindAttachment, Attachments: []Attachment{{FileID: "f"}}},
			res:  verdict(config.RoleOperator, ""),
			want: Decision{Verdict: verdict(config.RoleOperator, ""), AuditDeny: true, Polite: true},
		},
		{
			name: "operator: колбэк → аудит, БЕЗ polite (кнопки гасятся)",
			d:    allow,
			m:    Message{Kind: KindCallback, Callback: &Callback{Data: "x"}},
			res:  verdict(config.RoleOperator, ""),
			want: Decision{Verdict: verdict(config.RoleOperator, ""), AuditDeny: true},
		},
		{
			name: "operator без шва allowlist: даже команда не проходит",
			d:    denyAll,
			m:    Message{Kind: KindText, Text: "/stats"},
			res:  verdict(config.RoleOperator, ""),
			want: Decision{Verdict: verdict(config.RoleOperator, ""), AuditDeny: true, Polite: true},
		},
		{
			name: "owner text → deliver",
			m:    Message{Kind: KindText},
			res:  verdict(config.RoleOwner, ""),
			want: Decision{Verdict: verdict(config.RoleOwner, ""), Deliver: true},
		},
		{
			name: "owner attachment → deliver",
			m:    Message{Kind: KindAttachment},
			res:  verdict(config.RoleOwner, ""),
			want: Decision{Verdict: verdict(config.RoleOwner, ""), Deliver: true},
		},
		{
			name: "owner callback → deliver",
			m:    Message{Kind: KindCallback, Callback: &Callback{Data: "x"}},
			res:  verdict(config.RoleOwner, ""),
			want: Decision{Verdict: verdict(config.RoleOwner, ""), Deliver: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.d.Dispatch(tc.m, func(string, string, string, string) config.Verdict { return tc.res })
			if got != tc.want {
				t.Fatalf("Dispatch = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Гейт передаёт резолверу адрес сообщения как есть (канонический
// ResolvedPrincipal-контракт: transport, channel, user, chatType).
func TestDispatchResolverArgs(t *testing.T) {
	var gotTransport, gotChannel, gotUser, gotChatType string
	m := Message{
		Transport: "mattermost",
		Ref:       config.ChannelRef{Transport: "mattermost", Channel: "ch1", Thread: "t1"},
		From:      "user-9",
		ChatType:  "group",
		Kind:      KindText,
	}
	d := Dispatcher{}
	dec := d.Dispatch(m, func(tr, ch, u, ct string) config.Verdict {
		gotTransport, gotChannel, gotUser, gotChatType = tr, ch, u, ct
		return config.Verdict{Principal: config.Principal{Role: config.RoleDeny}, DenyKind: config.DenySilent}
	})
	if !dec.AuditDeny || dec.Deliver {
		t.Fatalf("ожидался deny, got %+v", dec)
	}
	if gotTransport != "mattermost" || gotChannel != "ch1" || gotUser != "user-9" || gotChatType != "group" {
		t.Fatalf("резолвер получил %q %q %q %q", gotTransport, gotChannel, gotUser, gotChatType)
	}
}
