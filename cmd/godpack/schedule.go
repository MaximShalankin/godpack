// schedule.go — Telegram management UI for automations (Phase 3).
//
// Design (согласовано с юзером 2026-09-17, см. «Управление из
// Telegram»):
// - /schedule — карточки с кнопками [▶️ Запустить][⏸/▶️][🗑] (частые
// действия в один тап; удаление с confirm);
// - /schedule add — двухшаговый: команда-скелет, промпт следующим
// сообщением (многострочный); /cancel отменяет;
// - /schedule run|edit|prompt — точечные операции;
// - JSON-документ в личке — полная автоматика (схема общая с инбоксом
//);
// - add/edit/prompt — только личка; просмотр и кнопки — и в группе.
//
// Все мутации конфига идут через withConfigUpdate (сериализованный
// read-modify-write, камень п.5); после каждой мутации воркер
// получает свежий снапшот из configStore (; ранее —
// собственный atomic.Value, камень п.9).

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- двухшаговый ввод (pending) ---

const (
	pendingAddJSON       = iota + 1 // ждём JSON новой автоматики
	pendingReplacePrompt            // ждём новый промпт существующей (/schedule prompt)
)

// schedulePending — один слот на чат; живёт только в памяти (рестарт listener'а
// роняет недописанный черновик — приемлемо и задокументировано в тикете).
type schedulePending struct {
	kind    int
	name    string // для pendingReplacePrompt
	expires time.Time
}

const schedulePendingTTL = 5 * time.Minute

var (
	schedulePendingMu sync.Mutex
	schedulePendings  = map[int64]*schedulePending{}
)

func setSchedulePending(chatID int64, p *schedulePending) {
	schedulePendingMu.Lock()
	defer schedulePendingMu.Unlock()
	p.expires = time.Now().Add(schedulePendingTTL)
	schedulePendings[chatID] = p
}

func getSchedulePending(chatID int64) (*schedulePending, bool) {
	schedulePendingMu.Lock()
	defer schedulePendingMu.Unlock()
	p, ok := schedulePendings[chatID]
	if !ok {
		return nil, false
	}
	if time.Now().After(p.expires) {
		delete(schedulePendings, chatID)
		return nil, false
	}
	return p, true
}

// cancelSchedulePending removes a pending draft; returns true if there was one.
func cancelSchedulePending(chatID int64) bool {
	schedulePendingMu.Lock()
	defer schedulePendingMu.Unlock()
	_, ok := schedulePendings[chatID]
	delete(schedulePendings, chatID)
	return ok
}

// trySchedulePendingMessage consumes a message as pending input. Returns true
// if the message was consumed (caller must skip further dispatch).
func trySchedulePendingMessage(config *Config, chatID, threadID int64, isGroup bool, text string) bool {
	p, ok := getSchedulePending(chatID)
	if !ok || isGroup {
		return false
	}
	if text == "/cancel" {
		cancelSchedulePending(chatID)
		sendNotify(config, chatID, threadID, "✖️ Ввод отменён")
		return true
	}
	if strings.HasPrefix(text, "/") {
		// Другая команда — черновик снимаем, команду обрабатываем как обычно.
		cancelSchedulePending(chatID)
		return false
	}
	switch p.kind {
	case pendingAddJSON:
		// Ошибка разбора/валидации — pending СОХРАНЯЕТСЯ: юзер может прислать
		// исправленный JSON следующим сообщением (или /cancel).
		added, problems, fatal := importAutomationsJSON(config, []byte(text))
		if fatal != nil || len(problems) > 0 {
			setSchedulePending(chatID, p)
			var sb strings.Builder
			if fatal != nil {
				fmt.Fprintf(&sb, "❌ %v", fatal)
			} else {
				fmt.Fprintf(&sb, "❌ Валидация не прошла:\n%s", strings.Join(problems, "\n"))
			}
			sb.WriteString("\n\nОтправьте исправленный JSON или /cancel")
			sendNotify(config, chatID, threadID, sb.String())
			return true
		}
		sendNotify(config, chatID, threadID, fmt.Sprintf(
			"✅ Сохранено: %s\nПроверить: /schedule run %s · список: /schedule",
			strings.Join(added, ", "), added[0]))
		cancelSchedulePending(chatID)
	case pendingReplacePrompt:
		cancelSchedulePending(chatID) // замена промпта — одноразовая
		err := withConfigUpdate(func(c *Config) error {
			for i := range c.Automations {
				if c.Automations[i].Name == p.name {
					c.Automations[i].Action.Prompt = text
					return nil
				}
			}
			return fmt.Errorf("автоматика %q не найдена", p.name)
		})
		if err != nil {
			sendNotify(config, chatID, threadID, fmt.Sprintf("❌ %v", err))
			return true
		}
		refreshAutomationSnapshot()
		sendNotify(config, chatID, threadID, fmt.Sprintf("✅ Промпт «%s» обновлён (%d символов)", p.name, len(text)))
	}
	return true
}

// refreshAutomationSnapshot просит воркер перечитать конфиг. Р3.1в
// : пуш отдельного снапшота упразднён — воркер читает store
// сам; имя сохранено как тонкий алиас requestLiveConfigReload (17 точек
// вызова; зачистка — при физическом переносе в internal/automation, Р1).
func refreshAutomationSnapshot() {
	requestLiveConfigReload()
}

// --- команда /schedule ---

func scheduleUsage() string {
	return `⏰ Автоматика = «триггер → действие»: по расписанию пересоздать сессию с промптом (spawn), вставить промпт в живую сессию (inject) или сделать разовый claude-прогон с итогом в топик (headless).

Создание — JSON'ом. Отправь /schedule add (или /schedule add {…} одной строкой), бот ждёт JSON следующим сообщением; .json-файл тоже годится.

Шаблон (скопируй и заполни):
{
  "name": "morning",
  "scope": "project",
  "project": "morning-ritual",
  "trigger": {"type": "time", "at": "09:00"},
  "action": {
    "type": "spawn",
    "session": "morning-ritual",
    "workdir": "~/Desktop/morning-ritual",
    "prompt": "Собери git-логи за сутки и доложи итог"
  }
}

Поля scope:
• scope — "project" | "personal"
• project — имя сессии-проекта; для scope=project можно не указывать, если заполнен action.session
• project-автоматика видна только в топике своего проекта; personal — только в личке

Поля trigger:
• type — только "time"
• at — "HH:MM", локальное время машины
• days — ["mon",…,"sun"], не задано = ежедневно

Поля action:
• type — spawn | inject | headless | instance | recipe
• session — имя сессии/топика
• workdir — обязателен для spawn/headless; для recipe — каталог проекта с recipes/ (не задан → путь сессии)
• prompt — что агенту делать (можно многострочный); для recipe — опциональная преамбула к протоколу
• recipe — имя сценария для type=recipe: recipes/<recipe>.json, прогон по стадиям с гейтами 

Необязательные: backend (имя из backends), avoid_peak (true/false), max_late_min (умолч. 120), if_missing (для inject: "spawn"|"skip"), max_turns и allowed_tools (для headless).

Управление:
/schedule — карточки с кнопками (▶️ запуск, ⏸ вкл/выкл, 🗑)
/schedule run <name> — запустить сейчас, вне расписания
/schedule edit <name> <time|days|backend|workdir|avoid_peak|max_late> <value>
/schedule prompt <name> — заменить промпт следующим сообщением
/schedule on|off|del <name>

В топике проекта видны и запускаются только его project-автоматики;
on/off своих — можно. Личные и чужие проектные — только в личке.
Создание/редактирование/удаление — только в личке (или web UI).`
}

func freshConfigOr(config *Config) *Config {
	if cfg := currentConfig(); cfg != nil {
		return cfg
	}
	return config
}

// importAutomationsJSON parses, strictly validates and upserts automations
// from JSON (единый путь: текстовое сообщение, /schedule add {…}, .json
// документ —; та же схема у инбокса). Разбор и
// валидация — в internal/automation (ParseJSON); здесь — upsert по имени:
// существующая с тем же name заменяется. Импорт всегда включает автоматику
// (enabled=true) — выключение кнопкой.
func importAutomationsJSON(config *Config, data []byte) (added []string, problems []string, fatal error) {
	valid, problems, fatal := parseAutomationsJSON(config, data)
	if fatal != nil || len(valid) == 0 {
		return nil, problems, fatal
	}
	err := withConfigUpdate(func(c *Config) error {
		for _, a := range valid {
			replaced := false
			for i := range c.Automations {
				if c.Automations[i].Name == a.Name {
					c.Automations[i] = a
					replaced = true
					break
				}
			}
			if !replaced {
				c.Automations = append(c.Automations, a)
			}
			added = append(added, a.Name)
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("сохранение конфига: %w", err)
	}
	refreshAutomationSnapshot()
	return added, problems, nil
}

// scheduleCallback — callback_data с именем автоматики (индекс ломается
// после удаления соседней карточки). При длинном имени — фолбэк на индекс.
func scheduleCallback(op, name string, idx int) string {
	data := "sch:" + op + ":" + name
	if len(data) <= 64 {
		return data
	}
	return fmt.Sprintf("sch:%s:%d", op, idx)
}

func scheduleCardKeyboard(name string, idx int, enabled, admin bool) [][]InlineKeyboardButton {
	toggle := InlineKeyboardButton{Text: "⏸", CallbackData: scheduleCallback("off", name, idx)}
	if !enabled {
		toggle = InlineKeyboardButton{Text: "▶️ вкл", CallbackData: scheduleCallback("on", name, idx)}
	}
	row := []InlineKeyboardButton{
		{Text: "▶️ Запустить", CallbackData: scheduleCallback("run", name, idx)},
		toggle,
	}
	if admin {
		row = append(row, InlineKeyboardButton{Text: "🗑", CallbackData: scheduleCallback("del", name, idx)})
	}
	return [][]InlineKeyboardButton{row}
}

func handleScheduleCallback(config *Config, cb *CallbackQuery) {
	parts := strings.SplitN(cb.Data, ":", 3)
	if len(parts) != 3 {
		return
	}
	op, key := parts[1], parts[2]

	cfg := freshConfigOr(config)
	access := scheduleAccessForCallback(cfg, cb)
	idx := -1
	var a *Automation
	if n, err := strconv.Atoi(key); err == nil {
		// Старые карточки: индекс (может устареть после удаления).
		if n < 0 || n >= len(cfg.Automations) {
			answerCallbackQuery(config, cb.ID, "⚠️ Список изменился — /schedule")
			return
		}
		idx = n
		a = &cfg.Automations[n]
	} else {
		for i := range cfg.Automations {
			if cfg.Automations[i].Name == key {
				idx = i
				a = &cfg.Automations[i]
				break
			}
		}
		if a == nil {
			answerCallbackQuery(config, cb.ID, "⚠️ Автоматика не найдена — /schedule")
			return
		}
	}

	if (op == "del" || op == "delc") && !access.manage() {
		answerCallbackQuery(config, cb.ID, "🔒 Удаление автоматик — только в личке")
		return
	}
	if (op == "run" || op == "on" || op == "off") && !access.visible(*a) {
		answerCallbackQuery(config, cb.ID, scheduleScopeError(*a).Error())
		return
	}

	switch op {
	case "run":
		automationRunAsync(a.Name)
		answerCallbackQuery(config, cb.ID, fmt.Sprintf("▶️ «%s» запущена", a.Name))

	case "on", "off":
		on := op == "on"
		name := a.Name
		err := withConfigUpdate(func(c *Config) error {
			if x := findAutomation(c, name); x != nil {
				x.Enabled = on
			}
			return nil
		})
		if err != nil {
			answerCallbackQuery(config, cb.ID, "❌ "+err.Error())
			return
		}
		refreshAutomationSnapshot()
		answerCallbackQuery(config, cb.ID, fmt.Sprintf("⏰ «%s»: %v", name, on))
		rerenderScheduleCard(config, cb, name)

	case "del":
		if cb.Message != nil {
			editMessageWithKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID,
				fmt.Sprintf("🗑 Удалить автоматику «%s»?", a.Name),
				scheduleKeyboardJSON([][]InlineKeyboardButton{{
					{Text: "✅ Да, удалить", CallbackData: scheduleCallback("delc", a.Name, idx)},
					{Text: "Отмена", CallbackData: scheduleCallback("delk", a.Name, idx)},
				}}))
		}

	case "delc":
		name := a.Name
		err := withConfigUpdate(func(c *Config) error {
			for i := range c.Automations {
				if c.Automations[i].Name == name {
					c.Automations = append(c.Automations[:i], c.Automations[i+1:]...)
					return nil
				}
			}
			return fmt.Errorf("уже удалена")
		})
		if err != nil {
			answerCallbackQuery(config, cb.ID, "❌ "+err.Error())
			return
		}
		refreshAutomationSnapshot()
		// state-запись не удаляем: писатель state-файла — только воркер
		// (инвариант), а осиротевшая запись безвредна.
		if cb.Message != nil {
			editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID,
				fmt.Sprintf("🗑 Автоматика «%s» удалена", name))
		}

	case "delk":
		rerenderScheduleCard(config, cb, a.Name)
	}
}

// rerenderScheduleCard redraws a card message after a mutation.
func rerenderScheduleCard(config *Config, cb *CallbackQuery, name string) {
	if cb.Message == nil {
		return
	}
	cfg := freshConfigOr(config)
	access := scheduleAccessForCallback(cfg, cb)
	for i, a := range cfg.Automations {
		if a.Name == name {
			st := loadAutomationState()
			editMessageWithKeyboard(cfg, cb.Message.Chat.ID, cb.Message.MessageID,
				formatAutomationCard(cfg, a, st[a.Name], time.Now()),
				scheduleKeyboardJSON(scheduleCardKeyboard(a.Name, i, a.Enabled, access.Admin)))
			return
		}
	}
	// удалена между действиями
	editMessageRemoveKeyboard(cfg, cb.Message.Chat.ID, cb.Message.MessageID,
		"⚠️ Автоматика удалена — /schedule")
}

// --- JSON-документ (личка) ---

// handleScheduleDocument imports automation(s) from an uploaded .json (общая
// схема с инбоксом). Returns true if the document was claimed.
func handleScheduleDocument(config *Config, chatID int64, doc *TelegramDocument) bool {
	if !strings.HasSuffix(strings.ToLower(doc.FileName), ".json") {
		return false
	}
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("godpack-schedule-%d.json", time.Now().UnixNano()))
	defer os.Remove(tmp)
	if err := downloadTelegramFile(config, doc.FileID, tmp); err != nil {
		sendNotify(config, chatID, 0, fmt.Sprintf("❌ Скачивание: %v", err))
		return true
	}
	data, err := os.ReadFile(tmp)
	if err != nil {
		sendNotify(config, chatID, 0, fmt.Sprintf("❌ Чтение: %v", err))
		return true
	}

	added, problems, fatal := importAutomationsJSON(config, data)
	var sb strings.Builder
	switch {
	case fatal != nil:
		fmt.Fprintf(&sb, "❌ %v", fatal)
	default:
		if len(added) > 0 {
			fmt.Fprintf(&sb, "✅ Добавлено/обновлено: %s", strings.Join(added, ", "))
		}
		if len(problems) > 0 {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			fmt.Fprintf(&sb, "⚠️ Отклонено валидацией:\n%s", strings.Join(problems, "\n"))
		}
	}
	sendNotify(config, chatID, 0, sb.String())
	return true
}

// --- telegram helpers ---
//: локальные сырые вызовы Bot API убраны — toast'ы идут
// через answerCallbackQuery (internal/telegram), правка клавиатуры —
// через editMessageWithKeyboard (internal/telegram), шим telegram_shim.go.

// scheduleKeyboardJSON собирает reply_markup для editMessageWithKeyboard.
func scheduleKeyboardJSON(buttons [][]InlineKeyboardButton) string {
	kb, _ := json.Marshal(map[string][][]InlineKeyboardButton{"inline_keyboard": buttons})
	return string(kb)
}
