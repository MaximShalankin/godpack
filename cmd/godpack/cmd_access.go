package main

// cmd_access.go — CLI политики доступа:
//
//	godpack access show [--json]
//
// Read-only: печатает секцию permissions и вычисленные дефолты. Источник
// истины — ~/.godpack.json; запись (set/grant/revoke) Ф3.

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
)

func cmdAccess(args []string) {
	if len(args) == 0 {
		accessUsage()
		os.Exit(1)
	}
	switch args[0] {
	case "show":
		cmdAccessShow(args[1:])
	case "set", "grant", "revoke", "deny", "allow":
		cmdAccessPolicy(args[0], args[1:])
	case "token":
		cmdAccessToken(args[1:])
	default:
		accessUsage()
		os.Exit(1)
	}
}

func accessUsage() {
	fmt.Fprintln(os.Stderr, `Usage: godpack access <command>

  show [--json]                          Политика: проект → сессия → дефолты.
  set --project P --agent full|gated [--session S] [--timeout-s N]
  grant --project P --pin PIN [--session S]   Разрешить опасный пин.
  deny  --project P --pin PIN [--session S]   Запретить пин (deny).
  allow --project P --pin PIN [--session S]   Снять deny.
  revoke --project P --pin PIN [--session S]  Снять грант/deny.
  token create --label L --pin P [flags]  Выпустить внешний токен (скоупы).
  token list [--json]                    Список токенов (без секретов).
  token revoke <id>                      Отозвать токен.

token create flags: --id ID, --label L, --project P (repeatable),
--pin PIN (repeatable), --json.

Изменения политики пишутся в ~/.godpack-logs/access.jsonl.`)
}

// accessAuditPath — audit изменений политики.
func accessAuditPath() string {
	return paths.LogsJoin("access.jsonl")
}

// cmdAccessPolicy — set|grant|revoke|deny|allow через единый Apply.
func cmdAccessPolicy(action string, args []string) {
	fs := flag.NewFlagSet("access "+action, flag.ExitOnError)
	project := fs.String("project", "", "проект (имя сессии реестра)")
	session := fs.String("session", "", "override на уровне сессии")
	pin := fs.String("pin", "", "id пина (grant/revoke/deny/allow)")
	autonomy := fs.String("agent", "", "full|gated (set)")
	timeoutS := fs.Int("timeout-s", 0, "таймаут ожидания разрешения (set)")
	_ = fs.Parse(args)

	applyAction := map[string]string{
		"set": permissions.ActionSetAgent, "grant": permissions.ActionGrant,
		"revoke": permissions.ActionRevoke, "deny": permissions.ActionDeny,
		"allow": permissions.ActionAllow,
	}[action]

	err := withConfigUpdate(func(cfg *Config) error {
		return permissions.Apply(&cfg.Permissions, applyAction,
			*project, *session, *pin, *autonomy, *timeoutS)
	})
	rec := permissions.AccessRecord{
		Actor: "cli", Action: applyAction, Project: *project,
		Session: *session, Pin: *pin, OK: err == nil,
	}
	if err != nil {
		rec.Error = err.Error()
	}
	if aerr := permissions.AppendAccessAudit(accessAuditPath(), rec); aerr != nil {
		logDebug("access audit: %v", aerr)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("ok: %s project=%s", action, *project)
	if *session != "" {
		fmt.Printf(" session=%s", *session)
	}
	if *pin != "" {
		fmt.Printf(" pin=%s", *pin)
	}
	if *autonomy != "" {
		fmt.Printf(" agent=%s", *autonomy)
	}
	fmt.Println()
}

// accessTokenStore — ~/.godpack/tokens (0600-файлы).
func accessTokenStore() *permissions.TokenStore {
	return permissions.NewTokenStore(filepath.Join(paths.Home(), ".godpack", "tokens"))
}

func cmdAccessToken(args []string) {
	if len(args) == 0 {
		accessUsage()
		os.Exit(1)
	}
	switch args[0] {
	case "create":
		cmdAccessTokenCreate(args[1:])
	case "list", "ls":
		cmdAccessTokenList(args[1:])
	case "revoke":
		cmdAccessTokenRevoke(args[1:])
	default:
		accessUsage()
		os.Exit(1)
	}
}

// tokenView — вывод без хеша секрета.
type tokenView struct {
	ID        string             `json:"id"`
	Label     string             `json:"label,omitempty"`
	CreatedAt time.Time          `json:"created_at"`
	Scopes    permissions.Scopes `json:"scopes"`
}

func viewOf(t permissions.Token) tokenView {
	return tokenView{ID: t.ID, Label: t.Label, CreatedAt: t.CreatedAt, Scopes: t.Scopes}
}

func cmdAccessTokenCreate(args []string) {
	fs := flag.NewFlagSet("access token create", flag.ExitOnError)
	id := fs.String("id", "", "id токена (kebab-case; по умолчанию из --label)")
	label := fs.String("label", "", "человеческое имя интеграции")
	var projects, pins stringList
	fs.Var(&projects, "project", "проект в скоупе (repeatable)")
	fs.Var(&pins, "pin", "пин в скоупе (repeatable)")
	role := fs.String("role", "", "роль: observer — read-only web UI; пусто = external (pins)")
	asJSON := fs.Bool("json", false, "машиночитаемый вывод")
	_ = fs.Parse(args)

	if *label == "" && *id == "" {
		fmt.Fprintln(os.Stderr, "Error: нужен --id или --label")
		os.Exit(1)
	}
	store := accessTokenStore()
	tokenID := strings.TrimSpace(*id)
	if tokenID == "" {
		tokenID = uniqueTokenID(store, tokenSlug(*label))
		if tokenID == "" {
			fmt.Fprintln(os.Stderr, "Error: не удалось вывести id из --label; укажите --id")
			os.Exit(1)
		}
	}
	tok, raw, err := store.Create(tokenID, *label, permissions.Scopes{
		Projects: projects, Pins: pins,
	}, *role)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if *asJSON {
		out, _ := json.MarshalIndent(map[string]any{
			"token": raw, "id": tok.ID, "label": tok.Label,
			"created_at": tok.CreatedAt, "scopes": tok.Scopes, "role": tok.Role,
		}, "", "  ")
		fmt.Println(string(out))
		return
	}
	fmt.Printf("token: %s\n", raw)
	fmt.Printf("  id: %s\n", tok.ID)
	if tok.Label != "" {
		fmt.Printf("  label: %s\n", tok.Label)
	}
	if tok.Role != "" {
		fmt.Printf("  role: %s\n", tok.Role)
	}
	fmt.Printf("  scopes: projects=%s pins=%s\n",
		emptyDash(strings.Join(tok.Scopes.Projects, ",")),
		emptyDash(strings.Join(tok.Scopes.Pins, ",")))
	fmt.Println("Сохраните токен: секрет не хранится в открытом виде.")
}

func cmdAccessTokenList(args []string) {
	fs := flag.NewFlagSet("access token list", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "машиночитаемый вывод")
	_ = fs.Parse(args)

	list, err := accessTokenStore().List()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	views := make([]tokenView, 0, len(list))
	for _, t := range list {
		views = append(views, viewOf(t))
	}
	if *asJSON {
		out, _ := json.MarshalIndent(map[string]any{"tokens": views, "count": len(views)}, "", "  ")
		fmt.Println(string(out))
		return
	}
	if len(views) == 0 {
		fmt.Println("токенов нет")
		return
	}
	for _, v := range views {
		fmt.Printf("%s\t%s\t%s\tprojects=%s\tpins=%s\n",
			v.ID, emptyDash(v.Label), v.CreatedAt.Format(time.RFC3339),
			emptyDash(strings.Join(v.Scopes.Projects, ",")),
			emptyDash(strings.Join(v.Scopes.Pins, ",")))
	}
}

func cmdAccessTokenRevoke(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: godpack access token revoke <id>")
		os.Exit(1)
	}
	if err := accessTokenStore().Revoke(args[0]); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("token %s revoked\n", args[0])
}

// uniqueTokenID — slug, при занятости добавляет -2, -3, …
func uniqueTokenID(store *permissions.TokenStore, base string) string {
	if base == "" {
		return ""
	}
	if _, err := store.Load(base); err != nil {
		return base
	}
	for i := 2; i < 100; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if _, err := store.Load(candidate); err != nil {
			return candidate
		}
	}
	return ""
}

// tokenSlug — kebab-case из человеческого имени (ASCII).
func tokenSlug(s string) string { return permissions.Slug(s) }

func emptyDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func cmdAccessShow(args []string) {
	fs := flag.NewFlagSet("access show", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "машиночитаемый вывод")
	_ = fs.Parse(args)

	cfg := currentConfig()
	if cfg == nil {
		fmt.Fprintln(os.Stderr, "Error: конфиг не загружен")
		os.Exit(1)
	}
	out, err := accessReport(cfg, *asJSON)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(out)
}

// accessReport рендерит политику; ошибка валидации не скрывает политику —
// она печатается предупреждением (runtime при этом fail-closed).
func accessReport(cfg *Config, asJSON bool) (string, error) {
	validationErr := ""
	if err := permissions.Validate(cfg.Permissions); err != nil {
		validationErr = err.Error()
	}
	pol := permissions.New(cfg.Permissions)

	if asJSON {
		raw, err := json.MarshalIndent(map[string]any{
			"permissions": cfg.Permissions,
			"defaults": map[string]any{
				"agent_autonomy": permissions.AutonomyFull,
				"pins":           "safe allow; dangerous deny",
			},
			"validation_error": validationErr,
		}, "", "  ")
		if err != nil {
			return "", err
		}
		return string(raw) + "\n", nil
	}

	var b strings.Builder
	owner := cfg.Permissions.Owner
	if owner == "" {
		owner = "(OS-пользователь)"
	}
	fmt.Fprintf(&b, "owner: %s\n", owner)
	names := make([]string, 0, len(cfg.Permissions.Projects))
	for name := range cfg.Permissions.Projects {
		names = append(names, name)
	}
	sort.Strings(names)
	fmt.Fprintf(&b, "projects: %d\n", len(names))
	for _, name := range names {
		proj := cfg.Permissions.Projects[name]
		mode, source := pol.Autonomy(name, "")
		fmt.Fprintf(&b, "\n%s\n  agent: %s (%s)", name, mode, source)
		if proj.Agent.TimeoutS > 0 {
			fmt.Fprintf(&b, ", timeout %ds", proj.Agent.TimeoutS)
		}
		b.WriteString("\n")
		if len(proj.Pins.Deny) > 0 {
			fmt.Fprintf(&b, "  pins deny: %s\n", strings.Join(proj.Pins.Deny, ", "))
		}
		if len(proj.Pins.Dangerous) > 0 {
			fmt.Fprintf(&b, "  pins dangerous: %s\n", strings.Join(proj.Pins.Dangerous, ", "))
		}
		if t := proj.Tools; len(t.Allow)+len(t.Deny)+len(t.Warn) > 0 {
			fmt.Fprintf(&b, "  tools: allow=%s deny=%s warn=%s\n",
				emptyDash(strings.Join(t.Allow, ",")), emptyDash(strings.Join(t.Deny, ",")),
				emptyDash(strings.Join(t.Warn, ",")))
		}
		sessions := make([]string, 0, len(proj.Sessions))
		for sname := range proj.Sessions {
			sessions = append(sessions, sname)
		}
		sort.Strings(sessions)
		for _, sname := range sessions {
			sp := proj.Sessions[sname]
			smode, ssource := pol.Autonomy(name, sname)
			fmt.Fprintf(&b, "  session %s: agent=%s (%s)", sname, smode, ssource)
			if len(sp.Pins.Deny) > 0 {
				fmt.Fprintf(&b, ", deny=%s", strings.Join(sp.Pins.Deny, ","))
			}
			if len(sp.Pins.Dangerous) > 0 {
				fmt.Fprintf(&b, ", dangerous=%s", strings.Join(sp.Pins.Dangerous, ","))
			}
			if t := sp.Tools; len(t.Allow)+len(t.Deny)+len(t.Warn) > 0 {
				fmt.Fprintf(&b, ", tools(allow=%s deny=%s warn=%s)",
					emptyDash(strings.Join(t.Allow, ",")), emptyDash(strings.Join(t.Deny, ",")),
					emptyDash(strings.Join(t.Warn, ",")))
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("\ndefaults: agent=full · safe-пины разрешены · dangerous-пины запрещены\n")
	if validationErr != "" {
		fmt.Fprintf(&b, "warning: %s\n", validationErr)
	}
	return b.String(), nil
}
