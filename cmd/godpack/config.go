package main

// Шим-слой над internal/config: реальные типы и
// файловые механизмы живут в пакете; здесь — type-алиасы и тонкие
// обёртки, чтобы остальные файлы пакета main не менялись до порции
// Р3.1(б). Доменные валидации (peak/interpreter/automations) остаются
// тут: они сцеплены с peak.go/automation.go и переедут в пакет в Р3.1(в).

import (
	"fmt"
	"io"
	"os"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/permissions"
)

// Типы переехали в internal/config; алиасы сохраняют имена для пакета main.
type (
	Config            = config.Config
	SessionInfo       = config.SessionInfo
	ChannelRef        = config.ChannelRef
	UIConfig          = config.UIConfig
	FeedConfig        = config.FeedConfig
	Automation        = config.Automation
	AutomationTrigger = config.AutomationTrigger
	AutomationAction  = config.AutomationAction
	PeakWindow        = config.PeakWindow
	InterpreterConfig = config.InterpreterConfig
	InstanceConfig    = config.InstanceConfig
)

func getConfigPath() string { return config.Path() }

// configLogw — куда loadConfig печатает диагностику. Hook-команды
// выключают: stderr хука виден владельцу рядом с deny-причиной,
// шум загрузки там неуместен. Шов вместо переписывания всех вызовов:
// часть main-склейки грузит конфиг напрямую, минуя hooks.LoadConfig.
var configLogw io.Writer = os.Stderr

func loadConfig() (*Config, error) { return loadConfigTo(configLogw) }

// loadConfigQuiet — без диагностики: watcher опрашивает конфиг каждые 10с.
func loadConfigQuiet() (*Config, error) { return loadConfigTo(io.Discard) }

// loadConfigTo = пакетная загрузка (миграция/нормализация/дефолты) +
// доменные валидации, которые остаются в main до Р3.1(в).
func loadConfigTo(logw io.Writer) (*Config, error) {
	cfg, err := config.LoadTo(logw)
	if err != nil {
		return nil, err
	}

	// Validate peak_windows (warn-only, see) — invalid windows are
	// dropped so they never produce wrong peak status in Telegram headers.
	if len(cfg.PeakWindows) > 0 {
		validated := make(map[string][]PeakWindow)
		for name, windows := range cfg.PeakWindows {
			for _, w := range windows {
				if err := validatePeakWindow(w); err != nil {
					fmt.Fprintf(logw, "[config] WARNING: peak_windows[%q] %v — skipped\n", name, err)
					continue
				}
				validated[name] = append(validated[name], w)
			}
		}
		cfg.PeakWindows = validated
	}

	// Validate interpreter config (warn-only, see)
	validateInterpreterConfig(cfg)

	// Validate automations (warn-only, see): invalid entries are
	// disabled in memory only — config file is never rewritten from here.
	validateAutomations(cfg)

	// Validate permissions (warn-only): runtime fail-closed
	// (unknown autonomy → gated); конфиг здесь не переписываем.
	if err := permissions.Validate(cfg.Permissions); err != nil {
		fmt.Fprintf(logw, "[config] WARNING: permissions: %v\n", err)
	}
	//: generic harness — warn-only, как остальные секции.
	validateGenericHarnessConfig(cfg, logw)

	//: локальные API-шлюзы — warn-only.
	for _, w := range config.ValidateProxies(cfg) {
		fmt.Fprintf(logw, "[config] WARNING: %s\n", w)
	}

	return cfg, nil
}

func saveConfigAtomic(cfg *Config) error { return config.SaveAtomic(cfg) }

func saveConfig(cfg *Config) error { return config.Save(cfg) }

// withConfigUpdate performs a serialized read-modify-write cycle:
// config.Update (lock → load → fn → atomic save) + запрос live-reload.
// Нюанс Р3.1а: Update грузит конфиг пакетным LoadTo — без доменных
// валидаций этой обёртки; унификация — Р3.1(в).
func withConfigUpdate(fn func(*Config) error) error {
	if err := config.Update(fn); err != nil {
		return err
	}
	requestLiveConfigReload()
	return nil
}

// getProjectsDir returns the base directory for projects
func getProjectsDir(cfg *Config) string { return config.GetProjectsDir(cfg) }

// validateProjectPath sanitizes and validates a project path to prevent path traversal attacks.
func validateProjectPath(baseDir, userPath string) (string, error) {
	return config.ValidateProjectPath(baseDir, userPath)
}

// resolveProjectPath resolves the full path for a project
func resolveProjectPath(cfg *Config, name string) string {
	return config.ResolveProjectPath(cfg, name)
}

// expandPath expands ~ to home directory
func expandPath(path string) string { return config.ExpandPath(path) }

// resolveProjectPathValidated resolves and validates a project path, preventing path traversal.
func resolveProjectPathValidated(cfg *Config, name string) (string, error) {
	return config.ResolveProjectPathValidated(cfg, name)
}

// looksLikeAbsolutePath detects paths like "Users/x/..." that are missing the leading "/"
func looksLikeAbsolutePath(path string) bool { return config.LooksLikeAbsolutePath(path) }

// sanitizeFileName extracts just the filename from a path, preventing directory traversal.
func sanitizeFileName(fileName string) string { return config.SanitizeFileName(fileName) }
