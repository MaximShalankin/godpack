package main

// cmd_setup.go: интерактивная первичная настройка
// (setup, было 127 строк в commands.go) и привязка группы (setGroup).
// Шаги setup выделены в функции — goto-метки исходной версии ушли
// естественно, поведение 1:1.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// setup — 4 шага: chat ID → группа (опционально) → хук+скилл → сервис.
func setup(botToken string) error {
	fmt.Println("🚀 godpack Setup")
	fmt.Println("===============")
	fmt.Println()

	config, err := setupBaseConfig(botToken)
	if err != nil {
		return err
	}

	offset, err := setupWaitForChatID(botToken, config)
	if err != nil {
		return err
	}

	setupWaitForGroup(config, offset)
	setupInstallSteps()
	printSetupUsage(config)
	return nil
}

// setupBaseConfig — конфиг, с которого стартует мастер.
// Существующий конфиг сохраняется: повторный `godpack setup` меняет только
// bot_token/chat_id/group_id, но не сессии, бэкенды и автоматизации.
// Новый конфиг включает Telegram (enabled=true): без этого у только что
// установленного godpack молчат уведомления и кнопки AskUserQuestion —
// ровно то поведение, которое унаследовал пустой Config{}. Явный
// enabled=false в существующем конфиге (пользователь выключил уведомления)
// не перетирается.
func setupBaseConfig(botToken string) (*Config, error) {
	existing, err := loadConfigQuiet()
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			// Битый конфиг не перезаписываем молча: пользователь может
			// потерять сессии. Пусть сначала починит или удалит файл.
			return nil, fmt.Errorf("existing config is unreadable (%v); fix or remove %s and retry", err, getConfigPath())
		}
		return &Config{
			BotToken: botToken,
			Sessions: make(map[string]*SessionInfo),
			Enabled:  true,
		}, nil
	}
	if existing == nil {
		return &Config{BotToken: botToken, Sessions: make(map[string]*SessionInfo), Enabled: true}, nil
	}
	existing.BotToken = botToken
	return existing, nil
}

// setupWaitForChatID — шаг 1: ждём первое сообщение боту, запоминаем chat ID.
func setupWaitForChatID(botToken string, config *Config) (offset int, err error) {
	fmt.Println("Step 1/4: Connecting to Telegram...")
	fmt.Println("📱 Send any message to your bot in Telegram")
	fmt.Println("   Waiting...")

	for {
		resp, err := telegramGet(botToken, fmt.Sprintf("%s/bot%s/getUpdates?offset=%d&timeout=30", telegramAPIBase(), botToken, offset))
		if err != nil {
			return 0, fmt.Errorf("failed to get updates: %w", err)
		}

		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
		resp.Body.Close()

		var updates TelegramUpdate
		if err := json.Unmarshal(body, &updates); err != nil {
			return 0, fmt.Errorf("failed to parse response: %w", err)
		}

		if !updates.OK {
			return 0, fmt.Errorf("telegram API error - check your bot token")
		}

		for _, update := range updates.Result {
			offset = update.UpdateID + 1
			// Только личка: неподтверждённый апдейт из группы (например,
			// после первого setup) иначе записал бы chat_id = ID группы,
			// и auth перестал бы принимать сообщения владельца.
			if update.Message.Chat.Type != "private" || update.Message.Chat.ID == 0 {
				continue
			}
			config.ChatID = update.Message.Chat.ID
			if err := saveConfig(config); err != nil {
				return 0, fmt.Errorf("failed to save config: %w", err)
			}
			fmt.Printf("✅ Connected! (User: @%s)\n\n", update.Message.From.Username)
			return offset, nil
		}

		time.Sleep(time.Second)
	}
}

// setupWaitForGroup — шаг 2 (опционально): до 30 секунд ждём сообщение в
// supergroup с топиками; тишина — скип (позже доступен godpack setgroup).
func setupWaitForGroup(config *Config, offset int) {
	fmt.Println("Step 2/4: Group setup (optional)")
	fmt.Println("   For session topics, create a Telegram group with Topics enabled,")
	fmt.Println("   add your bot as admin, and send a message there.")
	fmt.Println("   Or press Enter to skip...")

	// Non-blocking check for group message with timeout
	fmt.Println("   Waiting 30 seconds for group message...")

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		reqURL := fmt.Sprintf("%s/bot%s/getUpdates?offset=%d&timeout=5", telegramAPIBase(), config.BotToken, offset)
		resp, err := telegramClientGet(telegramHTTPClient, config.BotToken, reqURL)
		if err != nil {
			continue
		}

		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
		resp.Body.Close()

		var updates TelegramUpdate
		json.Unmarshal(body, &updates)

		for _, update := range updates.Result {
			offset = update.UpdateID + 1
			chat := update.Message.Chat
			// Как setGroup: только supergroup и только от владельца —
			// иначе первый же чужой апдейт привяжет чужую группу.
			if chat.Type != "supergroup" || update.Message.From.ID != config.ChatID {
				continue
			}
			config.GroupID = chat.ID
			saveConfig(config)
			fmt.Printf("✅ Group configured!\n\n")
			return
		}
	}
	fmt.Println("⏭️  Skipped (you can run 'godpack setgroup' later)")
}

// setupInstallSteps — шаги 3–4: хук+скилл Claude и фоновый сервис.
// Ошибки — предупреждения: setup не должен падать на частичных проблемах.
func setupInstallSteps() {
	fmt.Println("Step 3/4: Installing Claude hook and skill...")
	if err := installHook(); err != nil {
		fmt.Printf("⚠️  Hook installation failed: %v\n", err)
		fmt.Println("   You can install it later with: godpack install")
	}
	if err := installSkill(); err != nil {
		fmt.Printf("⚠️  Skill installation failed: %v\n", err)
	} else {
		fmt.Println()
	}

	fmt.Println("Step 4/4: Installing background service...")
	if err := installService(); err != nil {
		fmt.Printf("⚠️  Service installation failed: %v\n", err)
		fmt.Println("   You can start manually with: godpack listen")
	} else {
		fmt.Println()
	}
}

// printSetupUsage — финальный экран setup: подсказки зависят от того,
// привязана ли группа.
func printSetupUsage(config *Config) {
	fmt.Println("===============")
	fmt.Println("✅ Setup complete!")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  godpack           Start Claude Code in current directory")
	fmt.Println("  godpack -c        Continue previous session")
	fmt.Println()
	if config.GroupID != 0 {
		fmt.Println("Telegram commands (in your group):")
		fmt.Println("  /new <name>   Create new session")
		fmt.Println("  /list         List sessions")
	} else {
		fmt.Println("To enable Telegram session topics:")
		fmt.Println("  1. Create a group with Topics enabled")
		fmt.Println("  2. Add bot as admin")
		fmt.Println("  3. Run: godpack setgroup")
	}
}

// setGroup — привязка Telegram-группы (последующее сообщение в группе).
func setGroup(config *Config) error {
	fmt.Println("Send a message in the group where you want to use topics...")
	fmt.Println("(Make sure Topics are enabled in group settings)")

	offset := 0

	for {
		reqURL := fmt.Sprintf("%s/bot%s/getUpdates?offset=%d&timeout=30", telegramAPIBase(), config.BotToken, offset)
		resp, err := telegramClientGet(telegramHTTPClient, config.BotToken, reqURL)
		if err != nil {
			return err
		}

		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
		resp.Body.Close()

		var updates TelegramUpdate
		if err := json.Unmarshal(body, &updates); err != nil {
			continue
		}

		for _, update := range updates.Result {
			offset = update.UpdateID + 1
			chat := update.Message.Chat
			if chat.Type == "supergroup" && update.Message.From.ID == config.ChatID {
				config.GroupID = chat.ID
				if err := saveConfig(config); err != nil {
					return err
				}
				fmt.Printf("Group set: %d\n", chat.ID)
				fmt.Println("You can now create sessions with: /new <name>")
				return nil
			}
		}
	}
}
