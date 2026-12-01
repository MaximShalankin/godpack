package hooks

// Vault-гейт: PreToolUse-валидация заметок vault/ по
// vault_schema.json проекта — по образцу inbox-гейта. Ветка
// строго аддитивна: нет schema.json или путь вне vault/ — поведение хуков не
// меняется; существующие vault-проекты без схемы не задеваются.
//
// Сам контракт (схема, разбор имён/фронтматтера, валидация, wake-строка,
// vault-core) живёт в internal/vault. Здесь — хук-гейт
// (HookData/logDebug/telegram.SendMessage) и PostToolUse-реиндекс.
//
// Уровень строгости: схема явная и расширяемая (правка JSON), поэтому
// структурные нарушения — deny (невалидная заметка не появляется на диске).
// Исключение — Edit заметки, которая УЖЕ нарушает схему (легаси): её нельзя
// потребовать исправить одной правкой, поэтому такой Edit — warn.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/vault"
)

// --- гейт ---

type vaultHookDecision struct {
	Deny string // непусто → блокировать вызов (exit 2, текст агенту)
	Warn string // непусто → предупреждение в топик пишущего проекта
}

// assessVaultGate — адаптер vault-гейта к pre-tool pipeline (
// §2): чистая оценка → gateVerdict; применение (аудит/deny/notify) —
// pipeline. PostToolUse не блокирует: запись уже сделана, ветка реиндекса
// (vaultMaybeReindexAfterWrite) вызывается pipeline отдельно.
func assessVaultGate(cfg *tconfig.Config, hd *HookData, _ string) *gateVerdict {
	d := AssessVaultHookEvent(cfg, hd)
	if d == nil {
		return nil
	}
	v := &gateVerdict{Gate: "vault", Verdict: "warn", Reason: d.Warn}
	if d.Deny != "" {
		v.Verdict, v.Reason = "deny", d.Deny
	}
	return v
}

// AssessVaultHookEvent — главная оценка. nil = событие не касается vault.
// Чистая проверка: не зависит от GroupID/топика — доставка
// уведомлений (и её гейтинг) живёт в pipeline (deliverGateNotices).
func AssessVaultHookEvent(cfg *tconfig.Config, hd *HookData) *vaultHookDecision {
	if cfg == nil || hd == nil {
		return nil
	}
	if hd.HookEventName != "PreToolUse" {
		return nil // гейт записи: проверяем ДО записи, PostToolUse не нужен
	}
	if hd.ToolName == "Bash" {
		return vaultAssessBash(cfg, hd)
	}
	return vaultAssessToolWrite(cfg, hd)
}

func vaultAssessToolWrite(cfg *tconfig.Config, hd *HookData) *vaultHookDecision {
	path, ok := hookToolTargetPath(hd)
	if !ok || !strings.EqualFold(filepath.Ext(path), ".md") {
		return nil
	}
	absPath, ok := vault.MaybeVaultPath(path, hd.Cwd)
	if !ok {
		return nil
	}
	project, root, rel := vault.OwnerForPath(cfg, absPath)
	if project == "" || rel == "" {
		return nil // не vault проекта реестра
	}
	schema, err := vault.LoadSchema(root)
	if err != nil {
		return nil // нет схемы — проект живёт без гейта (обратная совместимость)
	}
	if vault.SkipRel(schema, rel) {
		return nil
	}

	content, ok := hookContentAfterToolCall(hd, absPath)
	if !ok {
		if hd.ToolName == "Edit" {
			return &vaultHookDecision{Warn: fmt.Sprintf(
				"⚠️ vault: Edit %s не проверен заранее (не удалось вычислить итог) — сверь с vault_schema.json",
				rel)}
		}
		return nil
	}

	if problems := vault.ValidateNote(schema, rel, content); len(problems) > 0 {
		// Легаси-заметка уже нарушает схему: требовать исправления «одной
		// правкой» нельзя — предупреждаем, не блокируем (deny только то,
		// что агент контролирует целиком: Write и правки валидных заметок).
		if hd.ToolName == "Edit" {
			if disk, err := os.ReadFile(absPath); err == nil {
				if cur := vault.ValidateNote(schema, rel, string(disk)); len(cur) > 0 {
					return &vaultHookDecision{Warn: fmt.Sprintf(
						"⚠️ vault: %s уже не соответствует схеме (%s); правка пропущена без проверки — приведи заметку к vault_schema.json",
						rel, strings.Join(cur, "; "))}
				}
			}
		}
		return &vaultHookDecision{Deny: fmt.Sprintf(
			"vault-контракт: %s не соответствует vault_schema.json: %s. Исправь поля и повтори (или перепиши заметку целиком через Write)",
			rel, strings.Join(problems, "; "))}
	}
	return nil
}

// vaultAssessBash — эвристика для записей мимо Write/Edit (как inbox-ветка):
// rm по заметкам — deny («архивируй»), mv/cp с читаемым источником —
// валидация содержимого под именем назначения, остальное — warn.
func vaultAssessBash(cfg *tconfig.Config, hd *HookData) *vaultHookDecision {
	cmd, _ := hd.ToolInput.Raw["command"].(string)
	if cmd == "" || !strings.Contains(cmd, "vault") {
		return nil
	}
	lower := strings.ToLower(cmd)

	var cands []string
	var lastRel string
	var lastSchema *vault.Schema
	for _, t := range hookBashTokens(cmd) {
		if !strings.Contains(t, "vault") || !strings.EqualFold(filepath.Ext(t), ".md") {
			continue
		}
		p := t
		if !filepath.IsAbs(p) && hd.Cwd != "" {
			p = filepath.Join(hd.Cwd, p)
		}
		project, root, rel := vault.OwnerForPath(cfg, p)
		if project == "" || rel == "" {
			continue
		}
		schema, err := vault.LoadSchema(root)
		if err != nil || vault.SkipRel(schema, rel) {
			continue
		}
		cands = append(cands, rel)
		lastRel, lastSchema = rel, schema
	}
	if len(cands) == 0 {
		return nil
	}

	// 1) Удаление заметок — deny, только если цель rm резолвится в
	// заметку vault (: rm /tmp/x при упоминании vault рядом —
	// не повод блокировать всю команду).
	for _, t := range removalTargets(cmd) {
		p := t
		if !filepath.IsAbs(p) && hd.Cwd != "" {
			p = filepath.Join(hd.Cwd, p)
		}
		project, root, rel := vault.OwnerForPath(cfg, p)
		if project == "" || rel == "" {
			continue
		}
		schema, err := vault.LoadSchema(root)
		if err != nil || vault.SkipRel(schema, rel) {
			continue
		}
		return &vaultHookDecision{Deny: fmt.Sprintf(
			"vault-контракт: удаление заметок запрещено — архивируй в vault/90_Archive/ (имя сохраняется для ссылок): %s", rel)}
	}

	// 2) mv/cp в vault: источник читаем → валидируем его содержимое под именем
	// назначения (архивация в 90_Archive/ отсеяна skip_dirs ещё в префильтре).
	fields := strings.Fields(lower)
	if len(fields) > 0 && (fields[0] == "mv" || fields[0] == "cp") {
		cmdFields := strings.Fields(cmd)
		if len(cmdFields) >= 2 {
			src := cmdFields[len(cmdFields)-2]
			if !filepath.IsAbs(src) && hd.Cwd != "" {
				src = filepath.Join(hd.Cwd, src)
			}
			if srcData, err := os.ReadFile(src); err == nil && lastSchema != nil {
				if problems := vault.ValidateNote(lastSchema, lastRel, string(srcData)); len(problems) > 0 {
					return &vaultHookDecision{Deny: fmt.Sprintf(
						"vault-контракт: mv/cp в %s заблокирован: %s — исправь и повтори",
						lastRel, strings.Join(problems, "; "))}
				}
				return nil
			}
		}
		return &vaultHookDecision{Warn: fmt.Sprintf(
			"⚠️ vault: mv/cp в vault (%s) мимо проверки содержимого — сверь с vault_schema.json",
			strings.Join(cands, ", "))}
	}

	// 3) Всё остальное (heredoc, tee, sed -i, …) — warn: содержимое из
	// shell-команды уверенно не извлекается, блокировать нельзя.
	return &vaultHookDecision{Warn: fmt.Sprintf(
		"⚠️ vault: запись через Bash (%s) не провалидирована — используй Write/Edit, сверь vault_schema.json",
		strings.Join(cands, ", "))}
}

// --- интеграция с vault-core (фаза C) ---

// vaultReindexAfterWrite — шов PostToolUse-реиндекса для pipeline
// : тесты подменяют, чтобы проверить вызов без vault-core CLI.
var vaultReindexAfterWrite = vaultMaybeReindexAfterWrite

// vaultMaybeReindexAfterWrite — PostToolUse на запись в vault проекта с
// включённым гейтом (есть schema.json) запускает `vault-core reindex --changed`
// детачем: индекс обновляется сразу после записи, даже если MCP-сессия не
// подключена (watcher в MCP — второй, независимый канал). Best-effort: нет CLI
// или ошибка — тихо в debug-лог, хук не ждёт и не блокирует.
func vaultMaybeReindexAfterWrite(cfg *tconfig.Config, hd *HookData, sessionName string) {
	path, ok := hookToolTargetPath(hd)
	if !ok || !strings.EqualFold(filepath.Ext(path), ".md") {
		return
	}
	absPath, ok := vault.MaybeVaultPath(path, hd.Cwd)
	if !ok {
		return
	}
	project, root, rel := vault.OwnerForPath(cfg, absPath)
	if project == "" || rel == "" {
		return
	}
	//: сам факт записи в vault — сигнал in.vault.note,
	// независимо от наличия vault-core (reindex ниже — best-effort).
	emitDedicatedPin(cfg, sessionName, "in.vault.note", map[string]any{
		"path":    rel,
		"project": project,
		"tool":    hd.ToolName,
	})
	bin := vault.CoreBin()
	if bin == "" {
		return
	}
	schema, err := vault.LoadSchema(root)
	if err != nil {
		return // проект без схемы — vault-core им не занимается
	}
	if vault.SkipRel(schema, rel) {
		return // 00_System/90_Archive в индекс не входят
	}

	cmd := exec.Command(bin, vaultReindexArgs(root, rel)...)
	cmd.Dir = root
	// п.2 (vault-core 0.11.1): stderr детачнутого reindex —
	// в debug-лог контура: exit 1 (--if-idle: индекс свободен, но
	// переиндексация упала) — настоящая ошибка, её след не теряем.
	if logPath := paths.DebugLog(); logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
			cmd.Stderr = f
			defer f.Close()
		}
	}
	if err := cmd.Start(); err != nil {
		logDebug("vault: reindex spawn failed (%s): %v", rel, err)
		return
	}
	logDebug("vault: reindex --changed --if-idle %s (pid %d)", rel, cmd.Process.Pid)
	_ = cmd.Process.Release() // детач: хук не ждёт и не собирает зомби
}

// vaultReindexArgs — команда точечного реиндекса после записи заметки.
// --if-idle (vault-core 0.11.1, п.2): индекс у живого
// serve/mcp/watch — штатный пропуск с exit 0 (изменения подхватит watcher
// владельца), отдельный детект живости не нужен: проба и действие — один
// flock. Без --if-idle CLI вернул бы exit 1 (MCPActive) — для людей.
func vaultReindexArgs(root, rel string) []string {
	return []string{"reindex", "--project", root, "--changed", rel, "--if-idle", "--quiet"}
}
