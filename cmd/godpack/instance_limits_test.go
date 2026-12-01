package main

// instance_limits_test.go —: лимит активных детей.

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/instances"
)

func intPtr(n int) *int { return &n }

func TestCheckInstanceCapacity(t *testing.T) {
	svc := instances.NewService(t.TempDir())
	cfg := func(n int) *Config {
		return &Config{Instance: InstanceConfig{MaxActive: intPtr(n)}}
	}

	// Дефолт (nil) — 8: пусто — ок. 0 — запрет. -1 — без лимита.
	if err := checkInstanceCapacity(&Config{}, svc, "proj"); err != nil {
		t.Fatalf("пустой проект при дефолте: %v", err)
	}
	if err := checkInstanceCapacity(cfg(0), svc, "proj"); err == nil {
		t.Fatal("max_active=0 должен запрещать детей")
	}
	if err := checkInstanceCapacity(cfg(-1), svc, "proj"); err != nil {
		t.Fatalf("max_active=-1 должен быть без лимита: %v", err)
	}

	// Две активные заявки: лимит 2 исчерпан, 3 — ещё можно.
	id1, err := svc.Request(instances.Request{Project: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	id2, err := svc.Request(instances.Request{Project: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	if err := checkInstanceCapacity(cfg(2), svc, "proj"); err == nil {
		t.Fatal("лимит 2 при двух заявках должен отказать")
	}
	if err := checkInstanceCapacity(cfg(3), svc, "proj"); err != nil {
		t.Fatalf("лимит 3 при двух заявках: %v", err)
	}
	// Воркер исключает свою заявку из подсчёта.
	if err := checkInstanceCapacityExcluding(cfg(2), svc, "proj", id2); err != nil {
		t.Fatalf("exclude своей заявки: %v", err)
	}
	_ = id1
}
