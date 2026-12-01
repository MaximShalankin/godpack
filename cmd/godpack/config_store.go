package main

// Единый владелец живого конфига listener'а.
// configStore наполняется при старте listen() (initConfigStore) и
// обновляется в refreshConfigStore: по флагу liveConfigReload (запрос из
// actions/web-настроек) или по mtime файла (ручные правки ~/.godpack.json
// остаются видимыми без рестарта). Потребители берут deep-clone через
// configStore.Snapshot(). До порции (в) воркеры automation/interp держат
// собственные атомарные снапшоты — set*Config вызывается из listener-цикла
// при каждом обновлении.

import (
	"os"
	"sync/atomic"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
)

// Лёгкая синхронизация listener'а с диском (S4 → Р3.1в):
// мутации конфига (actions, web-настройки, /schedule) просят перечитать
// ~/.godpack.json; store подхватывает это в refreshConfigStore. Запись
// флага безопасна из любых горутин.
var liveConfigReload atomic.Bool

// requestLiveConfigReload просит перечитать ~/.godpack.json.
func requestLiveConfigReload() {
	liveConfigReload.Store(true)
}

var (
	configStore   = config.NewStore(nil)
	lastConfigMod atomic.Value // time.Time — mtime файла при последней загрузке
)

// initConfigStore загружает конфиг в store при старте listener'а.
func initConfigStore() error {
	c, err := loadConfig() // полный путь: пакетный LoadTo + main-валидаторы
	if err != nil {
		return err
	}
	configStore.Replace(c)
	markConfigMod()
	return nil
}

// initConfigStoreOrFail — initConfigStore + снапшот для слушателя.
func initConfigStoreOrFail() (*Config, error) {
	if err := initConfigStore(); err != nil {
		return nil, err
	}
	return configStore.Snapshot(), nil
}

// refreshConfigStore перечитывает конфиг, если его попросили
// (liveConfigReload) или файл изменился на диске. Возвращает свежий
// снапшот или nil, если ничего не менялось / прочесть не удалось.
func refreshConfigStore() *Config {
	flagged := liveConfigReload.Swap(false)
	if !flagged && !configFileChanged() {
		return nil
	}
	c, err := loadConfig()
	if err != nil || c == nil {
		return nil
	}
	configStore.Replace(c)
	markConfigMod()
	return configStore.Snapshot()
}

// configFileChanged сравнивает mtime конфига с моментом последней загрузки.
func configFileChanged() bool {
	st, err := os.Stat(getConfigPath())
	if err != nil {
		return false
	}
	if v, ok := lastConfigMod.Load().(time.Time); ok {
		return !st.ModTime().Equal(v)
	}
	return true
}

// markConfigMod фиксирует mtime уже загруженной версии файла.
func markConfigMod() {
	if st, err := os.Stat(getConfigPath()); err == nil {
		lastConfigMod.Store(st.ModTime())
	}
}

// currentConfig возвращает актуальный снапшот для любого потребителя:
// refresh по mtime/флагу + Snapshot из store; если store ещё пуст
// (одноразовый процесс — хук, CLI-подкоманда), конфиг грузится с диска
// разово и кэшируется в процессе. Сломанный файл не возвращает nil:
// store хранит последний валидный снапшот (деградация вместо ошибки).
func currentConfig() *Config {
	refreshConfigStore()
	if c := configStore.Snapshot(); c != nil {
		return c
	}
	if c, err := loadConfig(); err == nil && c != nil {
		configStore.Replace(c)
		markConfigMod()
		return configStore.Snapshot()
	}
	return nil
}
