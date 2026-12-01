package main

// config_store_pins_test.go —: роутинг всегда идёт по снапшоту
// configStore; замена store другим потребителем видна следующему
// handleTextMessage без дискового reload и без mtime-события в его окне.

import "testing"

func TestMaybeRefreshConfigFollowsStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)

	oldCfg := &Config{ChatID: 1, Sessions: map[string]*SessionInfo{}}
	configStore.Replace(oldCfg)

	// другой потребитель (путь доставки) «съел» изменение и заменил store
	newCfg := &Config{ChatID: 1, Sessions: map[string]*SessionInfo{
		"fresh": {TopicID: 42, Path: "/tmp/x"},
	}}
	configStore.Replace(newCfg)

	got := maybeRefreshConfig(oldCfg)
	if got == oldCfg {
		t.Fatal("maybeRefreshConfig вернул протухшую переменную цикла")
	}
	if _, ok := got.Sessions["fresh"]; !ok {
		t.Fatalf("снапшот store не виден: %+v", got.Sessions)
	}

	// store пуст (не-listener контекст) — прежняя переменная
	configStore.Replace(nil)
	if got := maybeRefreshConfig(oldCfg); got != oldCfg {
		t.Fatal("при пустом store должна остаться прежняя переменная")
	}
	configStore.Replace(oldCfg) // не оставляем мусор другим тестам
}
