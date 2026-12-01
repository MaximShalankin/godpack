package main

// Шим-слой над internal/vault: схема, разбор имён/
// фронтматтера, валидация заметок, wake-строка STATE.md и провижининг
// vault-core живут в пакете; хук-гейт (HookData/logDebug/sendMessage) и
// PostToolUse-реиндекс остаются в main до волны hooks.

import "github.com/MaximShalankin/godpack/internal/vault"

type (
	vaultSchema = vault.Schema
	vaultType   = vault.Type
)

var (
	loadVaultSchema       = vault.LoadSchema
	vaultMaybeVaultPath   = vault.MaybeVaultPath
	vaultOwnerForPath     = vault.OwnerForPath
	vaultSkipRel          = vault.SkipRel
	vaultLegacyRel        = vault.LegacyRel
	validateVaultNote     = vault.ValidateNote
	parseVaultNoteName    = vault.ParseNoteName
	parseVaultFrontmatter = vault.ParseFrontmatter
	vaultStateLine        = vault.StateLine
	vaultCoreBin          = vault.CoreBin
	ensureVaultCore       = vault.EnsureCore
)

func init() {
	// Пакет не импортирует main — debug-логгер приходит швом.
	vault.DebugLog = logDebug
}
